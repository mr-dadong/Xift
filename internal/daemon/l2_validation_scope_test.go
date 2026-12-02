package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

func TestRootNeedsValidation(t *testing.T) {
	volStale := filepath.Join(t.TempDir(), "stalevol")
	volHealthy := filepath.Join(t.TempDir(), "healthyvol")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")

	policy := ValidationPolicy{
		StaleVolumes:   []string{volStale},
		WatchedVolumes: []string{volStale, volHealthy},
	}
	cases := []struct {
		name string
		root string
		want bool
	}{
		{"under stale volume", filepath.Join(volStale, "docs"), true},
		{"the stale volume itself", volStale, true},
		{"under resumable volume", filepath.Join(volHealthy, "docs"), false},
		{"outside every watched volume", filepath.Join(elsewhere, "docs"), true},
		{"sibling with a shared prefix", volHealthy + "2", true},
	}
	for _, tc := range cases {
		if got := rootNeedsValidation(tc.root, policy); got != tc.want {
			t.Errorf("%s: rootNeedsValidation(%q) = %t, want %t", tc.name, tc.root, got, tc.want)
		}
	}

	// Without a watcher there is no staleness signal and no replay: everything.
	for _, root := range []string{filepath.Join(volStale, "docs"), filepath.Join(volHealthy, "docs")} {
		if !rootNeedsValidation(root, ValidationPolicy{All: true}) {
			t.Errorf("All policy skipped %q", root)
		}
	}
}

// A whitelisted root is only re-enumerated when its volume could not be resumed.
func TestScheduleStartupValidationScopesToStaleVolumes(t *testing.T) {
	staleVol := filepath.Join(t.TempDir(), "stalevol")
	healthyVol := filepath.Join(t.TempDir(), "healthyvol")
	orphanVol := filepath.Join(t.TempDir(), "orphanvol")

	staleDocs := filepath.Join(staleVol, "docs")
	healthyDocs := filepath.Join(healthyVol, "docs")
	orphanDocs := filepath.Join(orphanVol, "docs")
	writeL2File(t, filepath.Join(staleDocs, "a.txt"), "staleword content")
	writeL2File(t, filepath.Join(healthyDocs, "b.txt"), "healthyword content")
	writeL2File(t, filepath.Join(orphanDocs, "c.txt"), "orphanword content")

	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := OpenL2Pipeline(ctx, dataDir, store, L2Config{
		Roots:   []string{staleDocs, healthyDocs, orphanDocs},
		Scanner: treeScanner{},
		Validation: ValidationPolicy{
			StaleVolumes:   []string{staleVol},
			WatchedVolumes: []string{staleVol, healthyVol},
		},
	})
	if err != nil {
		t.Fatalf("OpenL2Pipeline: %v", err)
	}
	defer p.Close()

	waitForL2(t, 5*time.Second, func() bool {
		keys, _, _ := p.searchKeys([]byte("staleword"), 0)
		return len(keys) == 1
	})
	// The orphan root is under no watched volume, so it is validated too.
	waitForL2(t, 5*time.Second, func() bool {
		keys, _, _ := p.searchKeys([]byte("orphanword"), 0)
		return len(keys) == 1
	})
	// The resumable volume's root must not have been enumerated.
	time.Sleep(300 * time.Millisecond)
	if keys, _, _ := p.searchKeys([]byte("healthyword"), 0); len(keys) != 0 {
		t.Fatalf("resumable volume's root was validated: %d hits", len(keys))
	}
}

// The zero-value policy is what tests and non-watch callers get: validate all.
func TestOpenPipelineWithoutPolicyValidatesEverything(t *testing.T) {
	root := t.TempDir()
	writeL2File(t, filepath.Join(root, "a.txt"), "defaultword content")
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := OpenL2Pipeline(ctx, dataDir, store, L2Config{Roots: []string{root}, Scanner: treeScanner{}})
	if err != nil {
		t.Fatalf("OpenL2Pipeline: %v", err)
	}
	defer p.Close()
	waitForL2(t, 5*time.Second, func() bool {
		keys, _, _ := p.searchKeys([]byte("defaultword"), 0)
		return len(keys) == 1
	})
}

// daemon.Run must hand the plan to the pipeline: a stale volume validates, a
// resumable one is left to the event replay.
func TestDaemonRunL2ValidationFollowsThePlan(t *testing.T) {
	run := func(t *testing.T, resumable bool) (*L2Pipeline, func()) {
		t.Helper()
		dataDir := t.TempDir()
		seedVolumeCursor(t, dataDir, 1, 900)
		marker := newRunState("prev", time.Now().Add(-time.Hour), []volRunInfo{
			{VolID: 1, Root: "x", Cursor: 900, Kind: cursorKindEphemeral},
		})
		if resumable {
			marker.Volumes[0].CursorKind = cursorKindJournal
			marker.Phase = runPhaseClean
			stopped := time.Now().Add(-time.Hour)
			marker.StoppedAt = &stopped
		} else {
			marker.Phase = runPhaseRunning
		}
		if err := saveRunState(runStatePath(dataDir), marker); err != nil {
			t.Fatalf("seed marker: %v", err)
		}

		volRoot := t.TempDir()
		docs := filepath.Join(volRoot, "docs")
		writeL2File(t, filepath.Join(docs, "a.txt"), "plansword content")

		prov := newFakeWatchProvider()
		ready := make(chan *L2Pipeline, 1)
		cfg := Config{
			DataDir:  dataDir,
			Endpoint: uniqueDaemonEndpoint(t),
			L2:       &L2Config{Roots: []string{docs}, Scanner: treeScanner{}},
			Watch: &WatchConfig{
				Provider: prov,
				Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: volRoot, SupportsJournal: resumable}},
				Enabled:  true,
				Window:   10 * time.Millisecond,
			},
			OnL2Ready: func(p *L2Pipeline) { ready <- p },
		}
		stop := startDaemonRun(t, cfg)
		var p *L2Pipeline
		select {
		case p = <-ready:
		case <-time.After(10 * time.Second):
			stop()
			t.Fatal("L2 pipeline never became ready")
		}
		return p, stop
	}

	t.Run("stale volume validates", func(t *testing.T) {
		p, stop := run(t, false)
		defer stop()
		waitForL2(t, 5*time.Second, func() bool {
			keys, _, _ := p.searchKeys([]byte("plansword"), 0)
			return len(keys) == 1
		})
	})

	t.Run("resumable volume is left to event replay", func(t *testing.T) {
		p, stop := run(t, true)
		defer stop()
		time.Sleep(500 * time.Millisecond)
		if keys, _, _ := p.searchKeys([]byte("plansword"), 0); len(keys) != 0 {
			t.Fatalf("content index was re-enumerated for a resumable volume: %d hits", len(keys))
		}
	})
}
