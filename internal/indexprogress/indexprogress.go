// Package indexprogress shares the progress of a one-shot elevated index build
// across the UAC boundary.
//
// The desktop host cannot observe the child process it launches via
// ShellExecuteExW: elevation forces `runas`, which gives us no stdio handles,
// and the daemon that normally reports `index.status` is paused for the
// duration of the build (it must release the data-dir lock). So the child
// publishes its own progress to a small JSON file that the host polls.
package indexprogress

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// FileName is the progress file inside the index data directory. It lives
// beside (not inside) the `index` directory, because `xift index --rebuild`
// removes that directory before scanning.
const FileName = "fast-progress.json"

// Phase describes what the build is doing right now.
type Phase string

const (
	// PhaseStarting is the window between process launch and the first volume.
	PhaseStarting Phase = "starting"
	// PhaseScanning covers volume enumeration and the per-volume scans.
	PhaseScanning Phase = "scanning"
	// PhaseCommitting covers final manifest commit/flush.
	PhaseCommitting Phase = "committing"
	// PhaseDone means the index is complete; the process exits next.
	PhaseDone Phase = "done"
	// PhaseFailed means the build aborted; Error carries the reason.
	PhaseFailed Phase = "failed"
)

// VolumeState mirrors the daemon's per-volume scan states.
type VolumeState string

const (
	VolumePending  VolumeState = "pending"
	VolumeScanning VolumeState = "scanning"
	VolumeDone     VolumeState = "done"
)

// Volume is one volume's position in the build.
type Volume struct {
	Root  string      `json:"root"`
	State VolumeState `json:"state"`
}

// Progress is the snapshot the host renders. Optional fields stay zero-valued
// so older readers keep working.
type Progress struct {
	Phase         Phase    `json:"phase"`
	CurrentVolume string   `json:"current_volume,omitempty"`
	IndexedNodes  uint64   `json:"indexed_nodes"`
	ElapsedMS     int64    `json:"elapsed_ms"`
	Volumes       []Volume `json:"volumes,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// Started reports whether any real work has been observed yet, so the UI can
// fall back to its indeterminate card during the first moments of a build.
func (p Progress) Started() bool {
	return p.Phase != "" || p.IndexedNodes > 0 || len(p.Volumes) > 0
}

var writeMu sync.Mutex

// Write publishes p at path atomically (temp file + rename) so a reader never
// observes a half-written document. A missing parent directory is created:
// `--rebuild` may have just removed the index tree.
func Write(path string, p Progress) error {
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
	data, err := json.Marshal(p)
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

// Read loads the progress file. Callers treat every error as "no progress yet"
// because the child writes the file a moment after it starts.
func Read(path string) (Progress, error) {
	if path == "" {
		return Progress{}, os.ErrNotExist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Progress{}, err
	}
	var p Progress
	if err := json.Unmarshal(data, &p); err != nil {
		return Progress{}, err
	}
	return p, nil
}

// Remove deletes the progress file, ignoring absence.
func Remove(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(path + ".tmp")
}

// Reporter periodically publishes a Progress document from live counters.
type Reporter struct {
	path  string
	start time.Time

	mu      sync.Mutex
	phase   Phase
	current string
	volumes []Volume
	base    uint64
	countFn func() uint64
	errMsg  string

	stop    chan struct{}
	done    chan struct{}
	started bool
	once    sync.Once
}

// NewReporter returns a reporter writing to path, or nil when path is empty
// (progress reporting disabled). The returned reporter is not started yet.
func NewReporter(path string) *Reporter {
	if path == "" {
		return nil
	}
	return &Reporter{
		path:  path,
		start: time.Now(),
		phase: PhaseStarting,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

// Start publishes the initial snapshot and then refreshes it on every tick.
func (r *Reporter) Start(interval time.Duration) {
	if r == nil {
		return
	}
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	r.publish()
	r.mu.Lock()
	r.started = true
	r.mu.Unlock()
	go func() {
		defer close(r.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.publish()
			}
		}
	}()
}

// SetVolumes declares the volumes (or targets) the build will walk.
func (r *Reporter) SetVolumes(roots []string) {
	if r == nil {
		return
	}
	vols := make([]Volume, 0, len(roots))
	for _, root := range roots {
		vols = append(vols, Volume{Root: root, State: VolumePending})
	}
	r.mu.Lock()
	r.volumes = vols
	if r.phase == PhaseStarting {
		r.phase = PhaseScanning
	}
	r.mu.Unlock()
	r.publish()
}

// BeginVolume marks root as in flight and starts counting its live nodes.
func (r *Reporter) BeginVolume(root string, count func() uint64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.current = root
	r.countFn = count
	r.phase = PhaseScanning
	for i := range r.volumes {
		if r.volumes[i].Root == root {
			r.volumes[i].State = VolumeScanning
		}
	}
	r.mu.Unlock()
	r.publish()
}

// EndVolume records root as committed and folds its node count into the total.
func (r *Reporter) EndVolume(root string, nodes uint64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.base += nodes
	r.countFn = nil
	if r.current == root {
		r.current = ""
	}
	for i := range r.volumes {
		if r.volumes[i].Root == root {
			r.volumes[i].State = VolumeDone
		}
	}
	r.mu.Unlock()
	r.publish()
}

// SetPhase records the coarse phase; PhaseDone survives until Close.
func (r *Reporter) SetPhase(phase Phase) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.phase = phase
	r.mu.Unlock()
	r.publish()
}

// SetError records the abort reason so the UI can explain the fallback.
func (r *Reporter) SetError(errMsg string) {
	if r == nil || errMsg == "" {
		return
	}
	r.mu.Lock()
	r.errMsg = errMsg
	r.phase = PhaseFailed
	r.mu.Unlock()
	r.publish()
}

// Close publishes the final snapshot and stops the refresh goroutine. Calling
// it without Start (or twice) is safe.
func (r *Reporter) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		started := r.started
		r.mu.Unlock()
		close(r.stop)
		if started {
			<-r.done
		}
		r.publish()
	})
}

func (r *Reporter) publish() {
	if r == nil || r.path == "" {
		return
	}
	r.mu.Lock()
	p := Progress{
		Phase:         r.phase,
		CurrentVolume: r.current,
		ElapsedMS:     time.Since(r.start).Milliseconds(),
		Error:         r.errMsg,
	}
	nodes := r.base
	if r.countFn != nil {
		nodes += r.countFn()
	}
	p.IndexedNodes = nodes
	if len(r.volumes) > 0 {
		p.Volumes = make([]Volume, len(r.volumes))
		copy(p.Volumes, r.volumes)
	}
	r.mu.Unlock()

	_ = Write(r.path, p)
}
