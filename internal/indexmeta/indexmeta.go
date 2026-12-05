// Package indexmeta persists what the last index build actually did: how long
// it took, how many nodes it committed and with what concurrency.
//
// The daemon reports live progress in memory only, so without this file the
// build duration disappears the moment the process exits — which is exactly the
// number a user wants to see after a two-minute first scan.
package indexmeta

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// FileName is the build summary inside the index data directory. It sits beside
// (not inside) `index`, because `xift index --rebuild` removes that directory.
const FileName = "index-build.json"

// VolumeScan records the collection tier one volume's scan actually took during
// this build, and why it downgraded. It is captured at build time on purpose:
// re-probing after the build runs in a different process and privilege level, so
// an unprivileged daemon would report "batch (no_privilege)" for a build that in
// fact ran the privileged MFT path.
type VolumeScan struct {
	Root   string `json:"root"`
	Mode   string `json:"mode"`
	Reason string `json:"reason,omitempty"`
}

// BuildSummary is the persisted outcome of one index build.
type BuildSummary struct {
	// FinishedAtMS is when the build stopped, in Unix milliseconds.
	FinishedAtMS int64 `json:"finished_at_ms"`
	// DurationMS is the wall time of the whole build.
	DurationMS int64 `json:"duration_ms"`
	// Nodes is the number of nodes committed by that build.
	Nodes uint64 `json:"nodes"`
	// Volumes is how many volumes (or explicit targets) took part.
	Volumes int `json:"volumes"`
	// Workers is the scan concurrency that was used.
	Workers int `json:"workers,omitempty"`
	// Partial marks a build that finished with volumes missing (an unreadable
	// disk, an aborted scan); the index is usable but incomplete.
	Partial bool `json:"partial,omitempty"`
	// Scans is the per-volume collection path this build actually took. Empty
	// for a build that never enumerated volumes (explicit targets).
	Scans []VolumeScan `json:"scans,omitempty"`
	// UniqueKeys is how many distinct (volume, node key) pairs the build left
	// live, i.e. how many filesystem objects it indexed.
	UniqueKeys uint64 `json:"unique_keys,omitempty"`
	// SharedKeyRows is Nodes minus UniqueKeys: rows that share a filesystem key
	// with another row. On NTFS that is normally a hardlink — one object reachable
	// through several paths, each of which stays separately searchable. It is a
	// structural count, not an error; a scanner bug would show up instead as two
	// rows resolving to the SAME path (see SharedKeySamples).
	SharedKeyRows uint64 `json:"shared_key_rows,omitempty"`
	// SharedKeySamples renders a few shared keys as "volID:nodeKey pathA | pathB".
	SharedKeySamples []string `json:"shared_key_samples,omitempty"`
}

// Path returns the summary path for a data directory.
func Path(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, FileName)
}

// FinishedAt is the build's completion time; the zero time when unset.
func (s BuildSummary) FinishedAt() time.Time {
	if s.FinishedAtMS <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(s.FinishedAtMS)
}

// Started reports whether the summary carries a real build.
func (s BuildSummary) Started() bool {
	return s.FinishedAtMS > 0 && s.DurationMS > 0
}

var writeMu sync.Mutex

// Write stores s at path atomically so a reader never sees a partial document.
func Write(path string, s BuildSummary) error {
	if path == "" {
		return nil
	}
	writeMu.Lock()
	defer writeMu.Unlock()

	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Read loads the summary at path.
func Read(path string) (BuildSummary, error) {
	if path == "" {
		return BuildSummary{}, os.ErrNotExist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return BuildSummary{}, err
	}
	var s BuildSummary
	if err := json.Unmarshal(data, &s); err != nil {
		return BuildSummary{}, err
	}
	return s, nil
}

// ReadDir loads dataDir's summary; a missing file is reported as (zero, false)
// rather than an error, because that is the normal state before any build.
func ReadDir(dataDir string) (BuildSummary, bool) {
	s, err := Read(Path(dataDir))
	if err != nil || !s.Started() {
		return BuildSummary{}, false
	}
	return s, true
}

// Remove deletes the summary, ignoring absence.
func Remove(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(path + ".tmp")
}
