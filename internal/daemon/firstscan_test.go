package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

// firstScanProvider is a deterministic read-only FSProvider for first-scan tests.
type firstScanProvider struct {
	provider.FSProvider

	mu      sync.Mutex
	recs    map[uint16][]provider.ScanRecord
	cursors map[uint16]uint64
	gates   map[uint16]chan struct{}
	errs    map[uint16]error
	scans   map[uint16]int
	events  chan provider.FileEvent
}

func newFirstScanProvider() *firstScanProvider {
	return &firstScanProvider{
		recs:    make(map[uint16][]provider.ScanRecord),
		cursors: make(map[uint16]uint64),
		gates:   make(map[uint16]chan struct{}),
		errs:    make(map[uint16]error),
		scans:   make(map[uint16]int),
		events:  make(chan provider.FileEvent, 32),
	}
}

func (p *firstScanProvider) setRecords(volID uint16, recs []provider.ScanRecord) {
	p.mu.Lock()
	p.recs[volID] = append([]provider.ScanRecord(nil), recs...)
	p.mu.Unlock()
}

func (p *firstScanProvider) scanCount(volID uint16) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scans[volID]
}

func (p *firstScanProvider) FullScan(ctx context.Context, vol provider.VolumeInfo, writer provider.SegmentWriter) (uint64, error) {
	p.mu.Lock()
	p.scans[vol.VolID]++
	gate := p.gates[vol.VolID]
	scanErr := p.errs[vol.VolID]
	p.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if scanErr != nil {
		return 0, scanErr
	}

	p.mu.Lock()
	recs := append([]provider.ScanRecord(nil), p.recs[vol.VolID]...)
	cursor := p.cursors[vol.VolID]
	p.mu.Unlock()
	for _, rec := range recs {
		if err := writer.WriteRecord(rec); err != nil {
			return 0, err
		}
	}
	return cursor, nil
}

func (p *firstScanProvider) Watch(ctx context.Context, vol provider.VolumeInfo, _ uint64, out chan<- provider.FileEvent) error {
	for {
		select {
		case ev := <-p.events:
			if ev.VolID != 0 && ev.VolID != vol.VolID {
				continue
			}
			ev.VolID = vol.VolID
			select {
			case out <- ev:
			case <-ctx.Done():
				return ctx.Err()
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func alphaRecords(volID uint16, prefix string, n int) []provider.ScanRecord {
	recs := []provider.ScanRecord{{
		VolID: volID, NodeKey: 10, ParentKey: 10, Name: fmt.Sprintf("vol%d", volID), Flags: storage.FlagDir,
	}}
	for i := 0; i < n; i++ {
		recs = append(recs, provider.ScanRecord{
			VolID: volID, NodeKey: uint64(11 + i), ParentKey: 10,
			Name: fmt.Sprintf("%s_%02d.txt", prefix, i), ModTime: 1_700_000_000_000_000_000,
		})
	}
	return recs
}

func openFirstScanStore(t *testing.T, dataDir string) *storage.Engine {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func waitFirstScan(t *testing.T, fs *firstScan) ipc.IndexStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := fs.IndexStatus()
		if !st.Scanning {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("first scan did not finish: %+v", fs.IndexStatus())
	return ipc.IndexStatus{}
}

// TestFirstScanRunsInBackgroundAndServesQueries verifies a fresh data directory
// starts the first scan automatically, indexed_nodes grows as volumes commit,
// and the daemon answers queries while the scan is still running.
func TestFirstScanRunsInBackgroundAndServesQueries(t *testing.T) {
	dataDir := t.TempDir()
	vol1 := provider.VolumeInfo{VolID: 1, RootPath: `C:\vol1`}
	vol2 := provider.VolumeInfo{VolID: 2, RootPath: `C:\vol2`}
	prov := newFirstScanProvider()
	prov.setRecords(1, alphaRecords(1, "alpha1", 2))
	prov.setRecords(2, alphaRecords(2, "alpha2", 3))
	gate := make(chan struct{})
	prov.gates[2] = gate

	ep := uniqueDaemonEndpoint(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			DataDir:  dataDir,
			Endpoint: ep,
			FirstScan: &FirstScanConfig{
				Enabled:  true,
				Provider: prov,
				Volumes:  []provider.VolumeInfo{vol1, vol2},
			},
			OnReady: func(string) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon not ready")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not shut down")
		}
	})

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	cli, err := ipc.Dial(dialCtx, ep)
	if err != nil {
		t.Fatalf("ipc.Dial: %v", err)
	}
	defer cli.Close()

	readStatus := func() ipc.IndexStatus {
		payload, err := cli.Admin(dialCtx, "index.status", nil)
		if err != nil {
			t.Fatalf("index.status: %v", err)
		}
		var st ipc.IndexStatus
		if err := json.Unmarshal(payload, &st); err != nil {
			t.Fatalf("decode index.status: %v (%s)", err, payload)
		}
		return st
	}

	deadline := time.Now().Add(5 * time.Second)
	var st ipc.IndexStatus
	for time.Now().Before(deadline) {
		st = readStatus()
		if st.Scanning && st.IndexedNodes == 3 && st.CurrentVolume == vol2.RootPath {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !st.Scanning || st.IndexedNodes != 3 {
		t.Fatalf("status during scan = %+v, want scanning with 3 indexed nodes", st)
	}
	if st.CurrentVolume != vol2.RootPath {
		t.Fatalf("current_volume = %q, want %q", st.CurrentVolume, vol2.RootPath)
	}

	meta, err := cli.QueryStart(dialCtx, "alpha", uint8(query.SortByName), false, '/')
	if err != nil {
		t.Fatalf("QueryStart during first scan: %v", err)
	}
	if meta.Total != 2 {
		t.Fatalf("query total during scan = %d, want committed volume's 2 files", meta.Total)
	}

	close(gate)
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st = readStatus()
		if !st.Scanning && st.Done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st.Scanning || !st.Done {
		t.Fatalf("status after scan = %+v, want done", st)
	}
	if st.IndexedNodes != 7 {
		t.Fatalf("indexed_nodes = %d, want 7", st.IndexedNodes)
	}

	meta, err = cli.QueryStart(dialCtx, "alpha", uint8(query.SortByName), false, '/')
	if err != nil {
		t.Fatalf("QueryStart after first scan: %v", err)
	}
	if meta.Total != 5 {
		t.Fatalf("query total after scan = %d, want 5", meta.Total)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "first-scan.done")); err != nil {
		t.Fatalf("completion marker: %v", err)
	}
}

// TestFirstScanSkipsWhenMarkerOrIndexExists verifies the trigger requires an
// empty index and the absence of the completion marker.
func TestFirstScanSkipsWhenMarkerOrIndexExists(t *testing.T) {
	t.Run("marker present", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dataDir, "first-scan.done"), []byte("done"), 0o600); err != nil {
			t.Fatal(err)
		}
		store := openFirstScanStore(t, dataDir)
		fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider()}, store, dataDir)
		if fs.shouldStart() {
			t.Fatal("first scan must not start when the completion marker exists")
		}
	})

	t.Run("index has nodes", func(t *testing.T) {
		dataDir := t.TempDir()
		seedDaemonTestIndex(t, dataDir, 2)
		store := openFirstScanStore(t, dataDir)
		fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider()}, store, dataDir)
		if fs.shouldStart() {
			t.Fatal("first scan must not start when the index already has nodes")
		}
	})

	t.Run("disabled", func(t *testing.T) {
		dataDir := t.TempDir()
		store := openFirstScanStore(t, dataDir)
		fs := newFirstScan(FirstScanConfig{Enabled: false, Provider: newFirstScanProvider()}, store, dataDir)
		if fs.shouldStart() {
			t.Fatal("first scan must not start when disabled")
		}
		fs.start(context.Background())
		if st := fs.IndexStatus(); st.Scanning || st.Done {
			t.Fatalf("disabled status = %+v, want idle", st)
		}
	})
}

// TestFirstScanIsolatesVolumeFailure verifies one failed volume records
// last_error, does not stop other volumes, and keeps the daemon usable.
func TestFirstScanIsolatesVolumeFailure(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	prov.setRecords(2, alphaRecords(2, "ok", 2))
	prov.errs[1] = errors.New("access denied")

	fs := newFirstScan(FirstScanConfig{
		Enabled:  true,
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: `C:\bad`}, {VolID: 2, RootPath: `C:\good`}},
	}, store, dataDir)
	fs.start(context.Background())
	defer fs.Close()

	st := waitFirstScan(t, fs)
	if st.Done != true || st.Scanning {
		t.Fatalf("status = %+v, want done after partial failure", st)
	}
	if st.IndexedNodes != 3 {
		t.Fatalf("indexed_nodes = %d, want 3 from the good volume", st.IndexedNodes)
	}
	if st.LastError == "" {
		t.Fatal("last_error is empty, want the failed volume error")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "first-scan.done")); err != nil {
		t.Fatalf("completion marker after partial failure: %v", err)
	}
	if got := store.LiveCount(); got != 3 {
		t.Fatalf("live count = %d, want 3", got)
	}
}

// TestFirstScanAllVolumesFailStaysRetryable verifies an overall failure records
// the error, leaves the marker unwritten, and does not kill the daemon.
func TestFirstScanAllVolumesFailStaysRetryable(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	prov.errs[1] = errors.New("volume 1 denied")
	prov.errs[2] = errors.New("volume 2 io error")

	fs := newFirstScan(FirstScanConfig{
		Enabled:  true,
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: `C:\bad1`}, {VolID: 2, RootPath: `C:\bad2`}},
	}, store, dataDir)
	fs.start(context.Background())
	defer fs.Close()

	st := waitFirstScan(t, fs)
	if st.Scanning || st.Done {
		t.Fatalf("status = %+v, want idle-and-incomplete after total failure", st)
	}
	if st.LastError == "" {
		t.Fatal("last_error is empty, want the failure reason")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "first-scan.done")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker after total failure: err=%v, want not exist", err)
	}
	if got := store.LiveCount(); got != 0 {
		t.Fatalf("live count = %d, want 0", got)
	}
}

// TestFirstScanConvergesWithLiveWatch verifies watch events delivered while the
// first scan is running do not produce duplicate rows and the final state
// matches the last event/scan value.
func TestFirstScanConvergesWithLiveWatch(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	vol := provider.VolumeInfo{VolID: 1, RootPath: `C:\vol`}
	prov := newFirstScanProvider()

	base := []provider.ScanRecord{{
		VolID: 1, NodeKey: 10, ParentKey: 10, Name: "vol", Flags: storage.FlagDir,
	}, {
		VolID: 1, NodeKey: 11, ParentKey: 10, Name: "a.txt", Size: 100,
	}}
	prov.setRecords(1, base)
	gate := make(chan struct{})
	prov.gates[1] = gate

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watch, err := startLiveWatch(ctx, store, WatchConfig{
		Provider:   prov,
		Volumes:    []provider.VolumeInfo{vol},
		Enabled:    true,
		Window:     5 * time.Millisecond,
		RetryDelay: 5 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer watch.Close()

	fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: prov, Volumes: []provider.VolumeInfo{vol}}, store, dataDir)
	fs.start(ctx)
	defer fs.Close()

	// The live event for b.txt arrives while the scan is gated; the scan then
	// emits the same key with the current on-disk size.
	prov.events <- provider.FileEvent{VolID: 1, Type: provider.EventCreate, NodeKey: 12, ParentKey: 10, NewName: "b.txt", Size: 200, Cursor: 5}
	prov.setRecords(1, append(append([]provider.ScanRecord(nil), base...), provider.ScanRecord{
		VolID: 1, NodeKey: 12, ParentKey: 10, Name: "b.txt", Size: 200,
	}))
	close(gate)

	st := waitFirstScan(t, fs)
	if !st.Done {
		t.Fatalf("status = %+v, want done", st)
	}

	countLive := func(name string) (int, int64) {
		snap := store.AcquireSnapshot()
		defer snap.Release()
		count := 0
		var size int64
		snap.ForEachLive(func(_ uint32, _ storage.HotNode, nodeName []byte) bool {
			if string(nodeName) == name {
				count++
			}
			return true
		})
		snap.ForEachLive(func(nodeID uint32, _ storage.HotNode, nodeName []byte) bool {
			if string(nodeName) == name {
				if cold, err := snap.ReadColdMeta(nodeID); err == nil {
					size = cold.Size
				}
			}
			return true
		})
		return count, size
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if n, size := countLive("b.txt"); n == 1 && size == 200 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n, size := countLive("b.txt"); n != 1 || size != 200 {
		t.Fatalf("b.txt rows=%d size=%d, want 1 row at size 200", n, size)
	}

	// A later event must still converge on the single row.
	prov.events <- provider.FileEvent{VolID: 1, Type: provider.EventModifyMeta, NodeKey: 12, ParentKey: 10, NewName: "b.txt", Size: 300, Cursor: 6}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, size := countLive("b.txt"); size == 300 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n, size := countLive("b.txt"); n != 1 || size != 300 {
		t.Fatalf("b.txt rows=%d size=%d after modify, want 1 row at size 300", n, size)
	}
}
