package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

func waitForTestCondition(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func progressiveVolumes() []provider.VolumeInfo {
	return []provider.VolumeInfo{
		{VolID: 1, RootPath: `C:\vol1`},
		{VolID: 2, RootPath: `C:\vol2`},
	}
}

// TestFirstScanProgressiveBaseline verifies a committed segment becomes
// queryable while the first scan is still running: volume 1 fills more than one
// segment while volume 2 stays gated, and the store must already hold nodes.
func TestFirstScanProgressiveBaseline(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	recs1 := alphaRecords(1, "first", 40)
	recs2 := alphaRecords(2, "late", 5)
	prov.setRecords(1, recs1)
	prov.setRecords(2, recs2)
	gate := make(chan struct{})
	prov.gates[2] = gate

	fs := newFirstScan(FirstScanConfig{
		Enabled:      true,
		Provider:     prov,
		Volumes:      progressiveVolumes(),
		SegmentNodes: 16,
	}, store, dataDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !fs.start(ctx) {
		t.Fatal("first scan did not start")
	}

	waitForTestCondition(t, 3*time.Second, func() bool { return store.LiveCount() > 0 })
	if st := fs.IndexStatus(); !st.Scanning {
		t.Fatalf("status = %+v, want scanning=true while volume 2 is still gated", st)
	}

	close(gate)
	waitForTestCondition(t, 3*time.Second, func() bool {
		st := fs.IndexStatus()
		return !st.Scanning && st.Done
	})
	if got, want := store.LiveCount(), uint64(len(recs1)+len(recs2)); got != want {
		t.Fatalf("LiveCount after scan = %d, want %d", got, want)
	}
}

// TestFirstScanSegmentLimit verifies the first scan uses its own segment cap
// (default 200k, explicitly overridable) independent of the storage default.
func TestFirstScanSegmentLimit(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)

	def := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider()}, store, dataDir)
	if got := def.segmentNodes; got != defaultFirstScanSegmentNodes {
		t.Fatalf("default segmentNodes = %d, want %d", got, defaultFirstScanSegmentNodes)
	}
	custom := newFirstScan(FirstScanConfig{Enabled: true, Provider: newFirstScanProvider(), SegmentNodes: 50_000}, store, dataDir)
	if got := custom.segmentNodes; got != 50_000 {
		t.Fatalf("custom segmentNodes = %d, want 50000", got)
	}
}

// TestFirstScanInterruptKeepsCommittedSegments verifies that cancelling in the
// middle of a first scan keeps the already committed segments, does not write
// the completion marker, and leaves them queryable after a reopen.
func TestFirstScanInterruptKeepsCommittedSegments(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	prov.setRecords(1, alphaRecords(1, "big", 40))
	prov.setRecords(2, alphaRecords(2, "gate", 5))
	prov.gates[2] = make(chan struct{})

	fs := newFirstScan(FirstScanConfig{
		Enabled:      true,
		Provider:     prov,
		Volumes:      progressiveVolumes(),
		SegmentNodes: 16,
	}, store, dataDir)
	ctx, cancel := context.WithCancel(context.Background())
	if !fs.start(ctx) {
		t.Fatal("first scan did not start")
	}
	waitForTestCondition(t, 3*time.Second, func() bool { return store.LiveCount() > 0 })

	cancel()
	fs.Close()
	committed := store.LiveCount()
	if committed == 0 {
		t.Fatal("no committed segments survived the interrupt")
	}
	if _, err := os.Stat(filepath.Join(dataDir, firstScanMarkerName)); !os.IsNotExist(err) {
		t.Fatalf("completion marker exists after an interrupted scan (stat err=%v)", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened := openFirstScanStore(t, dataDir)
	if got := reopened.LiveCount(); got != committed {
		t.Fatalf("LiveCount after reopen = %d, want %d committed before the interrupt", got, committed)
	}
}

// TestScanQueueBackpressure verifies the enumeration sink blocks when its
// bounded queue is full and resumes once the writer drains a record.
func TestScanQueueBackpressure(t *testing.T) {
	queue := make(chan []provider.ScanRecord, 2)
	sink := newScanQueueSink(context.Background(), queue, 1)
	rec := provider.ScanRecord{VolID: 1, NodeKey: 1, Name: "x.txt"}
	if err := sink.WriteRecord(rec); err != nil {
		t.Fatal(err)
	}
	if err := sink.WriteRecord(rec); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- sink.WriteRecord(rec) }()
	select {
	case err := <-done:
		t.Fatalf("third write completed without backpressure (err=%v)", err)
	case <-time.After(80 * time.Millisecond):
	}
	<-queue
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("write after drain: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("write did not resume after the queue drained")
	}
}

func parallelDeviceGroups([]provider.VolumeInfo) [][]int {
	return [][]int{{0}, {1}}
}

// TestFirstScanParallelDeviceGroupsOverlap verifies two device groups run
// their enumerators concurrently: both FullScan calls block inside the fake
// provider before either is released.
func TestFirstScanParallelDeviceGroupsOverlap(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	prov.setRecords(1, alphaRecords(1, "a", 5))
	prov.setRecords(2, alphaRecords(2, "b", 5))
	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	prov.gates[1] = gate1
	prov.gates[2] = gate2

	fs := newFirstScan(FirstScanConfig{
		Enabled:      true,
		Provider:     prov,
		Volumes:      progressiveVolumes(),
		GroupVolumes: parallelDeviceGroups,
	}, store, dataDir)
	if !fs.start(context.Background()) {
		t.Fatal("first scan did not start")
	}

	waitForTestCondition(t, 3*time.Second, func() bool {
		return prov.scanCount(1) > 0 && prov.scanCount(2) > 0
	})
	close(gate1)
	close(gate2)
	waitForTestCondition(t, 3*time.Second, func() bool {
		st := fs.IndexStatus()
		return !st.Scanning && st.Done
	})
}

// TestParallelScanPathIntegrity verifies parallel enumeration with rolling
// segment commits still yields parents before children: every committed node
// walks its parent chain to a volume root without cycles or dangling links.
func TestParallelScanPathIntegrity(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	prov.setRecords(1, alphaRecords(1, "a", 30))
	prov.setRecords(2, alphaRecords(2, "b", 30))

	fs := newFirstScan(FirstScanConfig{
		Enabled:      true,
		Provider:     prov,
		Volumes:      progressiveVolumes(),
		SegmentNodes: 8,
		GroupVolumes: parallelDeviceGroups,
	}, store, dataDir)
	if !fs.start(context.Background()) {
		t.Fatal("first scan did not start")
	}
	waitForTestCondition(t, 5*time.Second, func() bool {
		st := fs.IndexStatus()
		return !st.Scanning && st.Done
	})

	snap := store.AcquireSnapshot()
	defer snap.Release()
	type nodeInfo struct {
		parent uint32
		name   string
	}
	nodes := make(map[uint32]nodeInfo)
	for seg := 0; seg < snap.SegmentCount(); seg++ {
		ss := snap.SegmentSnapshotAt(seg)
		for i := uint32(0); i < ss.Count(); i++ {
			if ss.IsDeleted(i) {
				continue
			}
			id := ss.NodeIDAt(i)
			node, name, ok := snap.LookupNode(id)
			if !ok {
				t.Fatalf("node %d missing from the snapshot", id)
			}
			nodes[id] = nodeInfo{parent: node.ParentIdx, name: string(name)}
		}
	}
	if want := 2 * 31; len(nodes) != want {
		t.Fatalf("committed nodes = %d, want %d", len(nodes), want)
	}
	for id := range nodes {
		cur := id
		for hops := 0; ; hops++ {
			n := nodes[cur]
			if n.parent == storage.RootParentIdx {
				if !strings.HasPrefix(n.name, "vol") {
					t.Fatalf("root under node %d has name %q, want a volume root", id, n.name)
				}
				break
			}
			if _, ok := nodes[n.parent]; !ok {
				t.Fatalf("node %q references missing parent %d", n.name, n.parent)
			}
			cur = n.parent
			if hops > 64 {
				t.Fatalf("parent chain from %d does not terminate", id)
			}
		}
	}
}

// TestFirstScanStatusDistinguishesCommitted verifies index.status separates the
// nodes already committed (queryable) from the nodes written this run.
func TestFirstScanStatusDistinguishesCommitted(t *testing.T) {
	dataDir := t.TempDir()
	store := openFirstScanStore(t, dataDir)
	prov := newFirstScanProvider()
	prov.setRecords(1, alphaRecords(1, "big", 40))
	prov.setRecords(2, alphaRecords(2, "gate", 5))
	gate := make(chan struct{})
	prov.gates[2] = gate
	fs := newFirstScan(FirstScanConfig{
		Enabled:      true,
		Provider:     prov,
		Volumes:      progressiveVolumes(),
		SegmentNodes: 8,
	}, store, dataDir)
	t.Cleanup(func() {
		close(gate)
		fs.Close()
	})
	if !fs.start(context.Background()) {
		t.Fatal("first scan did not start")
	}

	waitForTestCondition(t, 3*time.Second, func() bool {
		st := fs.IndexStatus()
		return st.Scanning && st.IndexedNodes == 41 && st.CurrentVolume == `C:\vol2`
	})
	st := fs.IndexStatus()
	committed := store.LiveCount()
	if committed == 0 {
		t.Fatal("no segment was committed while the scan kept running")
	}
	if st.CommittedNodes != committed {
		t.Fatalf("committed_nodes = %d, want live count %d", st.CommittedNodes, committed)
	}
	if st.IndexedNodes < st.CommittedNodes {
		t.Fatalf("indexed_nodes = %d < committed_nodes = %d", st.IndexedNodes, st.CommittedNodes)
	}
}

// TestScanQueueSinkWriteBatch verifies WriteBatch chunks and flushes records
// identically to WriteRecord across chunk boundaries.
func TestScanQueueSinkWriteBatch(t *testing.T) {
	queue := make(chan []provider.ScanRecord, 8)
	sink := newScanQueueSink(context.Background(), queue, 4)
	recs := make([]provider.ScanRecord, 10)
	for i := range recs {
		recs[i] = provider.ScanRecord{VolID: 1, NodeKey: uint64(i + 1), Name: "f"}
	}
	if err := sink.WriteBatch(recs); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
	if err := sink.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	close(queue)

	var got int
	for chunk := range queue {
		got += len(chunk)
	}
	if got != len(recs) {
		t.Fatalf("total records = %d, want %d", got, len(recs))
	}
}
