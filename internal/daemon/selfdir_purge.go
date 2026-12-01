package daemon

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mr-dadong/Xift/internal/storage"
)

// purgeSelfDataDirAtStartup removes entries the index already holds for the
// daemon's own data directory.
//
// The live exclusion rule stops new writes, but an index built before it existed
// still carries the data dir and its descendants. The volume list comes from the
// MANIFEST, so only the path from each volume root to the data dir is walked
// instead of resolving every node's path.
//
// The pass is idempotent: when the data dir is not indexed (the normal case after
// the first cleanup) it writes nothing at all.
func purgeSelfDataDirAtStartup(store *storage.Engine, dataDir string) error {
	if store == nil || strings.TrimSpace(dataDir) == "" {
		return nil
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	roots := store.VolumeCursors()
	if len(roots) == 0 {
		return nil
	}

	var muts []storage.Mutation
	for _, vc := range roots {
		if vc.RootPath == "" {
			continue
		}
		rel, ok := volumeRelativePath(abs, vc.RootPath)
		if !ok || rel == "" {
			continue
		}
		for _, key := range selfSubtreeKeys(store, vc.VolID, rel) {
			muts = append(muts, storage.Mutation{
				Op:      storage.OpDelete,
				VolID:   vc.VolID,
				NodeKey: key,
			})
		}
	}
	if len(muts) == 0 {
		return nil
	}
	if err := store.ApplyBatch(muts); err != nil {
		return fmt.Errorf("daemon: purge self data dir entries: %w", err)
	}
	return nil
}

// selfSubtreeKeys returns the node keys of the data dir node and every live
// descendant of it, in this volume.
func selfSubtreeKeys(store *storage.Engine, volID uint16, rel string) []uint64 {
	segments := strings.Split(rel, "/")
	if len(segments) == 0 {
		return nil
	}

	snap := store.AcquireSnapshot()
	defer snap.Release()

	// Find the volume root NodeID, then follow the data dir's name path one
	// level at a time. Each step scans live nodes once and keeps only the
	// current frontier's children, so resident memory stays tiny.
	var rootID uint32
	foundRoot := false
	snap.ForEachLive(func(nodeID uint32, node storage.HotNode, _ []byte) bool {
		if node.VolID == volID && node.ParentIdx == storage.RootParentIdx {
			rootID = nodeID
			foundRoot = true
			return false
		}
		return true
	})
	if !foundRoot {
		return nil
	}

	current := rootID
	for _, want := range segments {
		var next uint32
		found := false
		snap.ForEachLive(func(nodeID uint32, node storage.HotNode, name []byte) bool {
			if node.VolID != volID || node.ParentIdx != current {
				return true
			}
			if strings.EqualFold(string(name), want) {
				next = nodeID
				found = true
				return false
			}
			return true
		})
		if !found {
			return nil
		}
		current = next
	}

	// BFS the subtree: one pass builds parent -> children only for nodes that
	// belong to the collected frontier's next level.
	children := make(map[uint32][]uint32, 64)
	snap.ForEachLive(func(nodeID uint32, node storage.HotNode, _ []byte) bool {
		if node.VolID != volID || nodeID == current {
			return true
		}
		if node.ParentIdx == storage.RootParentIdx || node.ParentIdx == storage.OrphanParentIdx {
			return true
		}
		children[node.ParentIdx] = append(children[node.ParentIdx], nodeID)
		return true
	})

	descIDs := make(map[uint32]struct{}, 64)
	if kids := children[current]; len(kids) > 0 {
		seen := map[uint32]struct{}{current: {}}
		queue := append([]uint32(nil), kids...)
		for head := 0; head < len(queue); head++ {
			id := queue[head]
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			descIDs[id] = struct{}{}
			queue = append(queue, children[id]...)
		}
	}

	keys := make([]uint64, 0, len(descIDs)+1)
	pending := make(map[uint32]struct{}, len(descIDs)+1)
	pending[current] = struct{}{}
	for id := range descIDs {
		pending[id] = struct{}{}
	}
	snap.ForEachKey(func(v uint16, nodeKey uint64, nodeID uint32) bool {
		if v != volID {
			return true
		}
		if _, ok := pending[nodeID]; ok {
			keys = append(keys, nodeKey)
			delete(pending, nodeID)
		}
		return len(pending) > 0
	})
	return keys
}

// volumeRelativePath reports dataDir's forward-slash path below volRoot, mirroring
// filter's volume-relative semantics without importing its unexported helpers.
func volumeRelativePath(dataDir, volRoot string) (string, bool) {
	data := strings.ReplaceAll(dataDir, "\\", "/")
	root := strings.ReplaceAll(volRoot, "\\", "/")
	root = strings.TrimSuffix(root, "/")

	if len(root) == 2 && root[1] == ':' {
		if len(data) < 2 || data[1] != ':' || !strings.EqualFold(data[:2], root) {
			return "", false
		}
		return strings.TrimPrefix(strings.TrimPrefix(data[2:], "/"), "/"), true
	}
	if root == "" {
		return strings.TrimPrefix(data, "/"), true
	}
	if !strings.HasPrefix(data, root) {
		return "", false
	}
	if len(data) == len(root) {
		return "", true
	}
	if data[len(root)] != '/' {
		return "", false
	}
	return data[len(root)+1:], true
}
