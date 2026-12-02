package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// cliBlockingProvider keeps the daemon's first scan running until released.
type cliBlockingProvider struct {
	provider.FSProvider
	gate chan struct{}
}

func (p *cliBlockingProvider) FullScan(ctx context.Context, _ provider.VolumeInfo, _ provider.SegmentWriter) (uint64, error) {
	select {
	case <-p.gate:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// TestStatusJSONIncludesIndex verifies `xift status --daemon --json` carries
// the first-scan state and the text mode prints a progress line.
func TestStatusJSONIncludesIndex(t *testing.T) {
	dataDir := t.TempDir()
	ep := uniqueCLIEndpoint(t)
	gate := make(chan struct{})
	prov := &cliBlockingProvider{gate: gate}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			FirstScan: &daemon.FirstScanConfig{
				Enabled:  true,
				Provider: prov,
				Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: `C:\`}},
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
		close(gate)
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not shut down")
		}
	})

	code, out, errStr := runCLI(t, "status", "--daemon", "--endpoint", ep, "--json")
	if code != 0 {
		t.Fatalf("status exited %d: %s", code, errStr)
	}
	var status DaemonStatusOutput
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatalf("decode status: %v (%s)", err, out)
	}
	if status.Index == nil {
		t.Fatalf("status JSON has no index field: %s", out)
	}
	if !status.Index.Scanning || status.Index.Done {
		t.Fatalf("index status = %+v, want scanning", *status.Index)
	}
	if status.Index.CurrentVolume != `C:\` {
		t.Fatalf("current volume = %q, want C:\\", status.Index.CurrentVolume)
	}

	code, out, errStr = runCLI(t, "status", "--daemon", "--endpoint", ep)
	if code != 0 {
		t.Fatalf("text status exited %d: %s", code, errStr)
	}
	if !strings.Contains(out, "IndexScanning:") || !strings.Contains(out, "true") {
		t.Fatalf("text status = %q, want an indexing progress line", out)
	}
}

// cliWritingGateProvider writes a fixed record burst, then keeps the scan
// running until released, so committed segments exist mid-scan.
type cliWritingGateProvider struct {
	provider.FSProvider
	gate    chan struct{}
	records int
}

func (p *cliWritingGateProvider) FullScan(ctx context.Context, vol provider.VolumeInfo, w provider.SegmentWriter) (uint64, error) {
	recs := []provider.ScanRecord{{VolID: vol.VolID, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir}}
	for i := 0; i < p.records; i++ {
		recs = append(recs, provider.ScanRecord{
			VolID: vol.VolID, NodeKey: uint64(i + 2), ParentKey: 1,
			Name: fmt.Sprintf("f%02d.txt", i),
		})
	}
	for _, rec := range recs {
		if err := w.WriteRecord(rec); err != nil {
			return 0, err
		}
	}
	select {
	case <-p.gate:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// TestStatusShowsCommittedNodes verifies the status output separates committed
// (queryable) nodes from written nodes while the scan is still running.
func TestStatusShowsCommittedNodes(t *testing.T) {
	dataDir := t.TempDir()
	ep := uniqueCLIEndpoint(t)
	gate := make(chan struct{})
	prov := &cliWritingGateProvider{gate: gate, records: 20}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			FirstScan: &daemon.FirstScanConfig{
				Enabled:      true,
				Provider:     prov,
				Volumes:      []provider.VolumeInfo{{VolID: 1, RootPath: `C:\`}},
				SegmentNodes: 8,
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
		close(gate)
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not shut down")
		}
	})

	var status DaemonStatusOutput
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		code, out, errStr := runCLI(t, "status", "--daemon", "--endpoint", ep, "--json")
		if code != 0 {
			t.Fatalf("status exited %d: %s", code, errStr)
		}
		status = DaemonStatusOutput{}
		if err := json.Unmarshal([]byte(out), &status); err != nil {
			t.Fatalf("decode status: %v (%s)", err, out)
		}
		if status.Index != nil && status.Index.IndexedNodes == 21 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status.Index == nil || status.Index.IndexedNodes != 21 {
		t.Fatalf("index status = %+v, want 21 written nodes while scanning", status.Index)
	}
	if status.Index.CommittedNodes != 16 {
		t.Fatalf("committed_nodes = %d, want 16 (two rolled segments of 8)", status.Index.CommittedNodes)
	}
	if !status.Index.Scanning {
		t.Fatalf("index status = %+v, want scanning=true", *status.Index)
	}

	code, out, errStr := runCLI(t, "status", "--daemon", "--endpoint", ep)
	if code != 0 {
		t.Fatalf("text status exited %d: %s", code, errStr)
	}
	if !strings.Contains(out, "CommittedNodes:   16") {
		t.Fatalf("text status = %q, want a committed nodes line", out)
	}
}
