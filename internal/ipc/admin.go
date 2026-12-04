package ipc

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mr-dadong/Xift/internal/indexmeta"
	"github.com/mr-dadong/Xift/internal/l2search"
	"github.com/mr-dadong/Xift/internal/storage"
)

// L2Status is the wire form of the L2 indexer counters.
type L2Status struct {
	Roots    []string       `json:"roots"`
	Indexed  int            `json:"indexed"`
	Deleted  int            `json:"deleted"`
	Batches  int            `json:"batches"`
	Skipped  map[string]int `json:"skipped,omitempty"`
	Paused   bool           `json:"paused"`
	DiskUsed int64          `json:"disk_used"`
	DiskCap  int64          `json:"disk_cap"`
}

// VolumeWatchStatus is the wire form of one volume's live-watch state.
type VolumeWatchStatus struct {
	VolID   uint16 `json:"vol_id"`
	Root    string `json:"root"`
	State   string `json:"state"`
	Cursor  uint64 `json:"cursor"`
	LastErr string `json:"last_error,omitempty"`
	Rebuilt uint64 `json:"rebuilt"`
	// StaleReason is set while the volume's index is known to lag the disk
	// (the changes made while no watcher was running cannot be replayed).
	// Optional: older daemons omit it rather than reporting an empty string.
	StaleReason string `json:"stale_reason,omitempty"`
	// Compensated counts completed compensating scans for this volume.
	Compensated uint64 `json:"compensated,omitempty"`
}

// WatchStatus is the wire form of the daemon's live-watch supervision.
type WatchStatus struct {
	Enabled bool                `json:"enabled"`
	Volumes []VolumeWatchStatus `json:"volumes"`
	// UnresolvedPaths counts events whose volume-relative path could not be
	// resolved, so content indexing skipped them. Optional: older daemons omit it.
	UnresolvedPaths uint64 `json:"unresolved_paths,omitempty"`
}

// IndexStatus is the wire form of the daemon's first-scan progress.
type IndexStatus struct {
	Scanning      bool   `json:"scanning"`
	Done          bool   `json:"done"`
	IndexedNodes  uint64 `json:"indexed_nodes"`
	CurrentVolume string `json:"current_volume,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	// Volumes reports the probed collection tier per volume. It is an additive
	// optional field: older clients ignore it and older daemons omit it.
	Volumes []VolumeScanStatus `json:"volumes,omitempty"`
	// Workers is the scan concurrency in use; ElapsedMS is the wall time of the
	// scan so far (running) or in total (done). Both are additive optional
	// fields with the same compatibility rule as Volumes.
	Workers   int   `json:"workers,omitempty"`
	ElapsedMS int64 `json:"elapsed_ms,omitempty"`
	// CommittedNodes is the number of nodes already committed to segments and
	// therefore queryable, as opposed to IndexedNodes (written this run).
	// Additive optional field: old clients ignore it, old daemons omit it.
	CommittedNodes uint64 `json:"committed_nodes,omitempty"`
	// LastBuild is the persisted outcome of the most recent completed build, so
	// the UI can report its duration after a daemon restart. Additive optional
	// field with the same compatibility rule as Volumes.
	LastBuild *indexmeta.BuildSummary `json:"last_build,omitempty"`
}

// VolumeScanStatus is the collection tier chosen for one volume, plus the
// reason the tier was downgraded when it was.
type VolumeScanStatus struct {
	Root   string `json:"root"`
	Mode   string `json:"mode"`
	Reason string `json:"reason,omitempty"`
}

// AdminIndex is implemented by the daemon's first-scan supervisor.
type AdminIndex interface {
	IndexStatus() IndexStatus
}

// WithIndexService attaches the first-scan status service handled by admin RPCs.
func WithIndexService(i AdminIndex) QueryBackendOption {
	return func(b *QueryBackend) { b.index = i }
}

// AdminWatch is implemented by the daemon's live-watch supervisor.
type AdminWatch interface {
	WatchStatus() WatchStatus
}

// WithWatchService attaches the live-watch status service handled by admin RPCs.
func WithWatchService(w AdminWatch) QueryBackendOption {
	return func(b *QueryBackend) { b.watch = w }
}

// AdminL2 is implemented by the daemon's L2 content pipeline.
type AdminL2 interface {
	AddRoot(dir string) ([]string, error)
	RemoveRoot(dir string) ([]string, error)
	Status() l2search.Stats
}

// WithL2Service attaches the L2 whitelist service handled by admin RPCs.
func WithL2Service(l2 AdminL2) QueryBackendOption {
	return func(b *QueryBackend) { b.l2 = l2 }
}

// Admin serves administrative JSON operations: snapshot packages and the L2
// content whitelist. Unknown operations are rejected without side effects.
func (b *QueryBackend) Admin(ctx context.Context, op string, payload []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch op {
	case "l2.add", "l2.remove":
		var req struct {
			Dir string `json:"dir"`
		}
		if err := decodeAdminReq(payload, &req); err != nil {
			return nil, err
		}
		if req.Dir == "" {
			return nil, &RPCError{Code: ErrBadRequest, Message: "dir is required"}
		}
		if b.l2 == nil {
			return nil, &RPCError{Code: ErrBadRequest, Message: "L2 content index is not enabled on this daemon"}
		}
		var (
			roots []string
			err   error
		)
		if op == "l2.add" {
			roots, err = b.l2.AddRoot(req.Dir)
		} else {
			roots, err = b.l2.RemoveRoot(req.Dir)
		}
		if err != nil {
			return nil, fmt.Errorf("ipc: %s: %w", op, err)
		}
		return json.Marshal(struct {
			Roots []string `json:"roots"`
		}{Roots: roots})

	case "l2.status":
		if b.l2 == nil {
			return json.Marshal(L2Status{Roots: []string{}})
		}
		st := b.l2.Status()
		out := L2Status{
			Roots:    st.Roots,
			Indexed:  st.Indexed,
			Deleted:  st.Deleted,
			Batches:  st.Batches,
			Skipped:  make(map[string]int, len(st.Skipped)),
			Paused:   st.Paused,
			DiskUsed: st.DiskUsed,
			DiskCap:  st.DiskCap,
		}
		for reason, n := range st.Skipped {
			if n > 0 {
				out.Skipped[reason.String()] = n
			}
		}
		if out.Roots == nil {
			out.Roots = []string{}
		}
		return json.Marshal(out)

	case "index.status":
		if b.index == nil {
			return json.Marshal(IndexStatus{})
		}
		return json.Marshal(b.index.IndexStatus())

	case "watch.status":
		if b.watch == nil {
			return json.Marshal(WatchStatus{Enabled: false, Volumes: []VolumeWatchStatus{}})
		}
		return json.Marshal(b.watch.WatchStatus())

	case "wal.status":
		if b.store == nil {
			return nil, &RPCError{Code: ErrInternal, Message: "storage engine unavailable"}
		}
		// The error field is additive: older clients read only the two counters.
		var rotateErr string
		if err := b.store.WALRotateError(); err != nil {
			rotateErr = err.Error()
		}
		return json.Marshal(struct {
			WALBytes     int64  `json:"wal_bytes"`
			WALRotations uint64 `json:"wal_rotations"`
			WALError     string `json:"wal_error,omitempty"`
		}{
			WALBytes:     b.store.WALBytes(),
			WALRotations: b.store.WALRotations(),
			WALError:     rotateErr,
		})

	case "snapshot.list":
		if b.store == nil {
			return nil, &RPCError{Code: ErrInternal, Message: "storage engine unavailable"}
		}
		return json.Marshal(struct {
			Snapshots []storage.SnapshotInfo `json:"snapshots"`
		}{Snapshots: b.store.Snapshots()})

	case "snapshot.export":
		var req struct {
			VolumeID uint16 `json:"volume_id"`
			OutDir   string `json:"out_dir"`
			Label    string `json:"label"`
			RootPath string `json:"root_path"`
		}
		if err := decodeAdminReq(payload, &req); err != nil {
			return nil, err
		}
		if req.OutDir == "" {
			return nil, &RPCError{Code: ErrBadRequest, Message: "out_dir is required"}
		}
		if b.store == nil {
			return nil, &RPCError{Code: ErrInternal, Message: "storage engine unavailable"}
		}
		pkg, err := b.store.ExportVolumeSnapshot(req.VolumeID, req.OutDir, storage.ExportOptions{
			VolumeLabel: req.Label,
			RootPath:    req.RootPath,
		})
		if err != nil {
			return nil, fmt.Errorf("ipc: snapshot.export: %w", err)
		}
		return json.Marshal(pkg)

	case "snapshot.import":
		var req struct {
			Package string `json:"package"`
		}
		if err := decodeAdminReq(payload, &req); err != nil {
			return nil, err
		}
		if req.Package == "" {
			return nil, &RPCError{Code: ErrBadRequest, Message: "package is required"}
		}
		if b.store == nil {
			return nil, &RPCError{Code: ErrInternal, Message: "storage engine unavailable"}
		}
		info, err := b.store.ImportVolumeSnapshot(req.Package)
		if err != nil {
			return nil, fmt.Errorf("ipc: snapshot.import: %w", err)
		}
		return json.Marshal(info)

	case "snapshot.remove":
		var req struct {
			ID uint32 `json:"id"`
		}
		if err := decodeAdminReq(payload, &req); err != nil {
			return nil, err
		}
		if b.store == nil {
			return nil, &RPCError{Code: ErrInternal, Message: "storage engine unavailable"}
		}
		if err := b.store.RemoveSnapshot(req.ID); err != nil {
			return nil, fmt.Errorf("ipc: snapshot.remove: %w", err)
		}
		return []byte(`{"removed":true}`), nil

	default:
		return nil, &RPCError{Code: ErrBadRequest, Message: "unknown admin operation " + op}
	}
}

func decodeAdminReq(payload []byte, dst any) error {
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	if err := json.Unmarshal(payload, dst); err != nil {
		return &RPCError{Code: ErrBadRequest, Message: "invalid admin payload: " + err.Error()}
	}
	return nil
}
