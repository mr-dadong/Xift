package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/fsatomic"
	"github.com/mr-dadong/Xift/internal/storage"
)

func TestRunStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := runStatePath(dir)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	st := newRunState("run-1", now, []volRunInfo{
		{VolID: 1, Root: `C:\`, Cursor: 4242, Kind: cursorKindJournal},
		{VolID: 2, Root: "/home", Cursor: 99, Kind: cursorKindEphemeral},
	})
	if err := saveRunState(path, st); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := loadRunState(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Phase != runPhaseRunning || got.RunID != "run-1" || !got.StartedAt.Equal(now) {
		t.Fatalf("header mismatch: %+v", got)
	}
	if got.StoppedAt != nil {
		t.Fatalf("stopped_at must be absent while running, got %v", got.StoppedAt)
	}
	if len(got.Volumes) != 2 {
		t.Fatalf("volumes = %d, want 2", len(got.Volumes))
	}
	if v, _ := got.previousVolume(1); v.Cursor != 4242 || v.CursorKind != cursorKindJournal || v.Root != `C:\` {
		t.Fatalf("volume 1 round trip: %+v", v)
	}
	if v, _ := got.previousVolume(2); v.CursorKind != cursorKindEphemeral {
		t.Fatalf("volume 2 kind = %q", v.CursorKind)
	}
}

func TestLoadRunStateMissingFile(t *testing.T) {
	_, err := loadRunState(filepath.Join(t.TempDir(), "index", "run_state.json"))
	if !errors.Is(err, errNoRunState) {
		t.Fatalf("err = %v, want errNoRunState", err)
	}
}

func TestLoadRunStateUnusable(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"truncated json", `{"version":1,"phase":"cle`},
		{"unknown version", `{"version":99,"phase":"clean"}`},
		{"empty file", ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := runStatePath(dir)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := loadRunState(path)
			if !errors.Is(err, errRunStateUnusable) {
				t.Fatalf("err = %v, want errRunStateUnusable", err)
			}
		})
	}
}

// A concurrent reader must never observe a half-written marker: the atomic
// replace is what makes "phase" trustworthy after a crash.
func TestRunStateWriteIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := runStatePath(dir)
	base := newRunState("run-0", time.Now(), []volRunInfo{{VolID: 1, Root: "/", Cursor: 1, Kind: cursorKindEphemeral}})
	if err := saveRunState(path, base); err != nil {
		t.Fatalf("seed: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	var readErr error
	var good int
	var mu sync.Mutex
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			// Readers use the same stable-read helper loadRunState uses. On
			// filesystems where the filter driver rejects a POSIX replace,
			// fsatomic falls back to remove+rename, so a reader may briefly see
			// "missing" - that is a transient, not a torn marker.
			data, err := fsatomic.ReadFile(path)
			if err != nil {
				continue
			}
			var probe runState
			if uerr := json.Unmarshal(data, &probe); uerr != nil {
				mu.Lock()
				readErr = uerr
				mu.Unlock()
				return
			}
			mu.Lock()
			good++
			mu.Unlock()
		}
	}()

	for i := 0; i < 40; i++ {
		st := newRunState("run-x", time.Now(), []volRunInfo{{VolID: 1, Root: "/", Cursor: uint64(i), Kind: cursorKindEphemeral}})
		if err := saveRunState(path, st); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("save %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	if readErr != nil {
		t.Fatalf("reader observed a torn marker: %v", readErr)
	}
	if good < 5 {
		t.Fatalf("only %d successful reads; the concurrent window was not exercised", good)
	}
}

func TestMarkRunStateClean(t *testing.T) {
	dir := t.TempDir()
	path := runStatePath(dir)
	st := newRunState("run-2", time.Now(), []volRunInfo{{VolID: 1, Root: "/", Cursor: 10, Kind: cursorKindEphemeral}})
	if err := saveRunState(path, st); err != nil {
		t.Fatalf("save: %v", err)
	}
	cursors := map[uint16]storage.VolumeCursor{1: {VolID: 1, Cursor: 777}}
	stop := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	if err := markRunStateClean(path, st, func(id uint16) (storage.VolumeCursor, bool) {
		vc, ok := cursors[id]
		return vc, ok
	}, stop); err != nil {
		t.Fatalf("mark clean: %v", err)
	}
	got, err := loadRunState(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Phase != runPhaseClean {
		t.Fatalf("phase = %q, want clean", got.Phase)
	}
	if got.StoppedAt == nil || !got.StoppedAt.Equal(stop) {
		t.Fatalf("stopped_at = %v, want %v", got.StoppedAt, stop)
	}
	if v, _ := got.previousVolume(1); v.Cursor != 777 {
		t.Fatalf("cursor = %d, want 777", v.Cursor)
	}
}

func TestMarkRunStateCleanWithoutState(t *testing.T) {
	if err := markRunStateClean(runStatePath(t.TempDir()), nil, nil, time.Now()); !errors.Is(err, errNoRunState) {
		t.Fatalf("err = %v, want errNoRunState", err)
	}
}
