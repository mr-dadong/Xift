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
	events  map[uint16]chan provider.FileEvent
}

func newFirstScanProvider() *firstScanProvider {
	return &firstScanProvider{
		recs:    make(map[uint16][]provider.ScanRecord),
		cursors: make(map[uint16]uint64),
		gates:   make(map[uint16]chan struct{}),
		errs:    make(map[uint16]error),
		scans:   make(map[uint16]int),
		events:  make(map[uint16]chan provider.FileEvent),
	}
}

func (p *firstScanProvider) eventChan(volID uint16) chan provider.FileEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := p.events[volID]
	if ch == nil {
		ch = make(chan provider.FileEvent, 32)
		p.events[volID] = ch
	}
	return ch
}

func (p *firstScanProvider) send(ev provider.FileEvent) {
	p.eventChan(ev.VolID) <- ev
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
	events := p.eventChan(vol.VolID)
	for {
		select {
		case ev := <-events:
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

// TestFirstScanSkipsWhenIndexExists verifies the trigger never reruns a scan
// when the index already holds nodes, with or without the completion marker.
func TestFirstScanSkipsWhenIndexExists(t *testing.T) {
	t.Run("non-empty index with marker", func(t *testing.T) {
		dataDir := t.TempDir()
		seedDaemonTestIndex(t, dataDir, 2)
		if err := os.WriteFile(filepath.Join(dataDir, firstScanMarkerName), []byte("done"), 0o600); err != nil {
			t.Fatal(err)
		}
		store := openFirstScanStore(t, dataDir)
		fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider()}, store, dataDir)
		if fs.shouldStart() {
			t.Fatal("first scan must not start when the index already has nodes")
		}
		st := fs.IndexStatus()
		if !st.Done || st.Scanning {
			t.Fatalf("status = %+v, want an already-complete index", st)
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
		st := fs.IndexStatus()
		if !st.Done || st.Scanning {
			t.Fatalf("status = %+v, want an already-complete index", st)
		}
		if st.IndexedNodes != store.LiveCount() || st.IndexedNodes == 0 {
			t.Fatalf("indexed_nodes = %d, want existing live count %d", st.IndexedNodes, store.LiveCount())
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

// TestFirstScanRebuildsWhenMarkerPresentButIndexEmpty verifies the completion
// marker never suppresses a rebuild when the index itself is empty or missing.
func TestFirstScanRebuildsWhenMarkerPresentButIndexEmpty(t *testing.T) {
	t.Run("empty index", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dataDir, firstScanMarkerName), []byte("done"), 0o600); err != nil {
			t.Fatal(err)
		}
		store := openFirstScanStore(t, dataDir)
		fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider()}, store, dataDir)
		if !fs.shouldStart() {
			t.Fatal("first scan must start when the index is empty even if the marker exists")
		}
		if st := fs.IndexStatus(); st.Done {
			t.Fatalf("status before scan = %+v, want done=false for an empty index", st)
		}
	})

	t.Run("index directory removed", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dataDir, firstScanMarkerName), []byte("done"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(dataDir, "index")); err != nil {
			t.Fatal(err)
		}
		store := openFirstScanStore(t, dataDir)
		fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider()}, store, dataDir)
		if !fs.shouldStart() {
			t.Fatal("first scan must start when the index directory is missing")
		}
	})
}

// TestFirstScanEmptyVolumesCompleteOnce verifies a successful scan of volumes
// that yield no records marks this process done and writes the marker, while a
// later start still treats the empty index as retryable.
func TestFirstScanEmptyVolumesCompleteOnce(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	vols := []provider.VolumeInfo{{VolID: 1, RootPath: `C:\`}}
	fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider(), Volumes: vols}, store, dataDir)
	if !fs.start(context.Background()) {
		t.Fatal("first scan must start for an empty index")
	}
	defer fs.Close()

	deadline := time.Now().Add(2 * time.Second)
	for fs.IndexStatus().Scanning {
		if time.Now().After(deadline) {
			t.Fatal("scan did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := fs.IndexStatus()
	if !st.Done || st.Scanning || st.IndexedNodes != 0 {
		t.Fatalf("status = %+v, want done with zero nodes", st)
	}
	if _, err := os.Stat(filepath.Join(dataDir, firstScanMarkerName)); err != nil {
		t.Fatalf("completion marker: %v", err)
	}

	// The marker alone must not make the empty index look complete next time.
	fs2 := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider(), Volumes: vols}, store, dataDir)
	if fs2.IndexStatus().Done {
		t.Fatal("empty index must not report done just because the marker exists")
	}
	if !fs2.shouldStart() {
		t.Fatal("empty index with a marker must stay retryable")
	}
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
	if st.Done || st.Scanning {
		t.Fatalf("status = %+v, want incomplete after partial failure", st)
	}
	if st.IndexedNodes != 3 {
		t.Fatalf("indexed_nodes = %d, want 3 from the good volume", st.IndexedNodes)
	}
	if st.LastError == "" {
		t.Fatal("last_error is empty, want the failed volume error")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "first-scan.done")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker after partial failure: err=%v, want not exist", err)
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

// TestFirstScanOutOfOrderEventDoesNotBrickRestart verifies a watch event whose
// parent is not indexed yet (common while the first scan is still running) is
// dropped without poisoning the WAL, so the daemon can be reopened.
func TestFirstScanOutOfOrderEventDoesNotBrickRestart(t *testing.T) {
	dataDir := t.TempDir()
	vol1 := provider.VolumeInfo{VolID: 1, RootPath: `C:\vol1`}
	vol2 := provider.VolumeInfo{VolID: 2, RootPath: `C:\vol2`}
	prov := newFirstScanProvider()
	prov.setRecords(1, alphaRecords(1, "alpha1", 1))
	prov.setRecords(2, alphaRecords(2, "alpha2", 1))
	gate := make(chan struct{})
	prov.gates[2] = gate

	ep := uniqueDaemonEndpoint(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		done <- Run(ctx, Config{
			DataDir:  dataDir,
			Endpoint: ep,
			FirstScan: &FirstScanConfig{
				Enabled:  true,
				Provider: prov,
				Volumes:  []provider.VolumeInfo{vol1, vol2},
			},
			Watch: &WatchConfig{
				Provider:   prov,
				Volumes:    []provider.VolumeInfo{vol1, vol2},
				Enabled:    true,
				Window:     5 * time.Millisecond,
				RetryDelay: 5 * time.Millisecond,
			},
			OnReady: func(string) { close(ready) },
		})
		close(stopped)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop during cleanup")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon not ready")
	}

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer dialCancel()
	cli, err := ipc.Dial(dialCtx, ep)
	if err != nil {
		t.Fatalf("ipc.Dial: %v", err)
	}
	defer cli.Close()

	readIndex := func() (ipc.IndexStatus, bool) {
		payload, aerr := cli.Admin(dialCtx, "index.status", nil)
		if aerr != nil {
			return ipc.IndexStatus{}, false
		}
		var st ipc.IndexStatus
		if json.Unmarshal(payload, &st) != nil {
			return ipc.IndexStatus{}, false
		}
		return st, true
	}
	waitIndex := func(pred func(ipc.IndexStatus) bool) ipc.IndexStatus {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if st, ok := readIndex(); ok && pred(st) {
				return st
			}
			time.Sleep(5 * time.Millisecond)
		}
		st, _ := readIndex()
		t.Fatalf("index condition not met: %+v", st)
		return ipc.IndexStatus{}
	}

	// Wait until vol1's segment is committed (its file is queryable), so its
	// root key is a live directory when the valid event arrives.
	commitDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(commitDeadline) {
		meta, qerr := cli.QueryStart(dialCtx, "alpha1_00", uint8(query.SortByName), false, '/')
		if qerr == nil && meta.Total == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	meta, err := cli.QueryStart(dialCtx, "alpha1_00", uint8(query.SortByName), false, '/')
	if err != nil || meta.Total != 1 {
		t.Fatalf("vol1 segment not committed before event: total=%d err=%v", meta.Total, err)
	}

	// vol2's parent is missing (its scan is gated); vol1's root now exists.
	// Both batches are deferred while vol2's dense build is active.
	prov.send(provider.FileEvent{VolID: 2, Type: provider.EventCreate, NodeKey: 99, ParentKey: 999, NewName: "orphan2.txt", Cursor: 1})
	prov.send(provider.FileEvent{VolID: 1, Type: provider.EventCreate, NodeKey: 50, ParentKey: 10, NewName: "live1.txt", Cursor: 2})

	close(gate)
	waitIndex(func(st ipc.IndexStatus) bool { return st.Done })

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		meta, err = cli.QueryStart(dialCtx, "live1", uint8(query.SortByName), false, '/')
		if err == nil && meta.Total == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("QueryStart after watch event: %v", err)
	}
	if meta.Total != 1 {
		t.Fatalf("valid watch event not applied after commit: total=%d", meta.Total)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not shut down")
	}

	// The WAL must replay cleanly on the next start despite the out-of-order event.
	ep2 := uniqueDaemonEndpoint(t)
	ctx2, cancel2 := context.WithCancel(context.Background())
	ready2 := make(chan struct{})
	done2 := make(chan error, 1)
	stopped2 := make(chan struct{})
	go func() {
		done2 <- Run(ctx2, Config{DataDir: dataDir, Endpoint: ep2, OnReady: func(string) { close(ready2) }})
		close(stopped2)
	}()
	t.Cleanup(func() {
		cancel2()
		select {
		case <-stopped2:
		case <-time.After(10 * time.Second):
			t.Error("reopened daemon did not stop during cleanup")
		}
	})
	select {
	case <-ready2:
	case err := <-done2:
		t.Fatalf("reopen after out-of-order watch event: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("reopened daemon not ready")
	}
	cancel2()
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("reopened daemon shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("reopened daemon did not shut down")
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
	prov.send(provider.FileEvent{VolID: 1, Type: provider.EventCreate, NodeKey: 12, ParentKey: 10, NewName: "b.txt", Size: 200, Cursor: 5})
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
	prov.send(provider.FileEvent{VolID: 1, Type: provider.EventModifyMeta, NodeKey: 12, ParentKey: 10, NewName: "b.txt", Size: 300, Cursor: 6})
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
