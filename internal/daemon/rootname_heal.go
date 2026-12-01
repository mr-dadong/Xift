package daemon

import (
	"fmt"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// volumeRootRef identifies one persisted volume root node awaiting a name check.
// nodeKey is what OpRename addresses the node by; root is the volume's recorded
// root path, from which the bare name is recomputed.
type volumeRootRef struct {
	volID   uint16
	nodeKey uint64
	root    string
	name    string
}

// persistedVolumeRoots lists every volume root node the index holds, with the
// volume's recorded root path.
//
// The volume list comes from the MANIFEST, so the node walk can stop as soon as
// every volume's root has been seen instead of reading the whole index. The node
// key is recovered from keys.idx (segments) or the MemTable, because OpRename is
// key-addressed and HotNode does not carry the key.
func persistedVolumeRoots(store *storage.Engine) []volumeRootRef {
	if store == nil {
		return nil
	}
	cursors := store.VolumeCursors()
	if len(cursors) == 0 {
		return nil
	}
	rootPathByVol := make(map[uint16]string, len(cursors))
	for _, vc := range cursors {
		rootPathByVol[vc.VolID] = vc.RootPath
	}

	snap := store.AcquireSnapshot()
	defer snap.Release()

	type rootHit struct {
		nodeID uint32
		name   string
	}
	hits := make(map[uint16]rootHit, len(rootPathByVol))
	if mem := snap.MemTable(); mem != nil {
		mem.ForEachLive(func(nodeID uint32, node storage.HotNode, name []byte) bool {
			if node.ParentIdx != storage.RootParentIdx {
				return true
			}
			if _, want := rootPathByVol[node.VolID]; want {
				hits[node.VolID] = rootHit{nodeID: nodeID, name: string(name)}
			}
			return len(hits) < len(rootPathByVol)
		})
	}
	if len(hits) < len(rootPathByVol) {
		snap.ForEachLive(func(nodeID uint32, node storage.HotNode, name []byte) bool {
			if node.ParentIdx != storage.RootParentIdx {
				return true
			}
			vol := node.VolID
			if _, want := rootPathByVol[vol]; !want {
				return true
			}
			if _, seen := hits[vol]; !seen {
				hits[vol] = rootHit{nodeID: nodeID, name: string(name)}
			}
			return len(hits) < len(rootPathByVol)
		})
	}
	if len(hits) == 0 {
		return nil
	}

	keys := make(map[uint32]uint64, len(hits))
	// MemTable keys first: a healed entry may live there and shadow a segment.
	if mem := snap.MemTable(); mem != nil {
		mem.ForEachKey(func(volID uint16, nodeKey uint64, nodeID uint32) bool {
			if _, want := hits[volID]; want && hits[volID].nodeID == nodeID {
				keys[nodeID] = nodeKey
			}
			return true
		})
	}
	for _, seg := range snap.Segments() {
		if len(keys) == len(hits) {
			break
		}
		seg.ForEachKey(func(volID uint16, nodeKey uint64, nodeID uint32) bool {
			if h, ok := hits[volID]; ok && h.nodeID == nodeID {
				if _, seen := keys[nodeID]; !seen {
					keys[nodeID] = nodeKey
				}
			}
			return true
		})
	}

	out := make([]volumeRootRef, 0, len(hits))
	for volID, h := range hits {
		key, ok := keys[h.nodeID]
		if !ok || key == 0 {
			// Without the key OpRename cannot address the node; leave it alone.
			continue
		}
		ref := volumeRootRef{volID: volID, nodeKey: key, name: h.name, root: rootPathByVol[volID]}
		out = append(out, ref)
	}
	return out
}

// healVolumeRootNames rewrites persisted volume root names that violate the bare
// name contract (a trailing separator, or a relative "." form) so rebuilt paths
// stop carrying a doubled separator.
//
// It renames the root node in place, keeping its NodeID and every parent/child
// link, and writes nothing when the names are already valid.
func healVolumeRootNames(store *storage.Engine, roots []volumeRootRef) error {
	if store == nil || len(roots) == 0 {
		return nil
	}
	muts := make([]storage.Mutation, 0, len(roots))
	for _, r := range roots {
		if r.root == "" || !provider.VolumeRootNeedsHeal(r.name, r.root) {
			continue
		}
		muts = append(muts, storage.Mutation{
			Op:      storage.OpRename,
			VolID:   r.volID,
			NodeKey: r.nodeKey,
			Name:    provider.VolumeRootNodeName(r.root),
		})
	}
	if len(muts) == 0 {
		return nil
	}
	if err := store.ApplyBatch(muts); err != nil {
		return fmt.Errorf("daemon: heal volume root names: %w", err)
	}
	return nil
}

// healVolumeRootNamesAtStartup logs-and-continues: a failure must never keep the
// daemon from serving, so it is returned for the caller to report rather than
// propagated as a startup error.
func healVolumeRootNamesAtStartup(store *storage.Engine) error {
	return healVolumeRootNames(store, persistedVolumeRoots(store))
}
