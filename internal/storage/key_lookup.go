package storage

import (
	"fmt"
	"sort"
	"strings"
)

// NodeKeyRef identifies one node by its volume and filesystem key.
type NodeKeyRef struct {
	VolID   uint16
	NodeKey uint64
}

// KeyAudit summarises how live rows map onto filesystem keys.
//
// One row per filesystem object is the common case, but not a requirement: a
// hardlinked file legitimately has one row per path while sharing a single
// (volume, key). Those extra rows are separate, searchable paths, so
// SharedKeyRows is a structural count, not an error. What it does expose is a
// scanner that emitted the SAME path twice, which the resolved samples reveal.
type KeyAudit struct {
	Total         uint64   // live key rows scanned
	UniqueKeys    uint64   // distinct (volID, nodeKey) pairs
	SharedKeyRows uint64   // rows beyond the first for a repeated key (hardlinks)
	Samples       []string // up to sampleLimit repeated keys with both paths
}

// AuditKeys counts duplicate keys across every live segment. It is intended for
// post-build diagnostics (an explicit rebuild), not for the steady-state path:
// it materialises one reference per live node and sorts them.
//
// Samples carry the resolved path of the repeated row. Two rows for one key mean
// the same filesystem object was reached twice; the paths tell whether that came
// from two distinct tree locations (a link followed twice) or one location
// emitted twice.
func (e *Engine) AuditKeys(sampleLimit int) KeyAudit {
	var audit KeyAudit
	if e == nil {
		return audit
	}
	snap := e.AcquireSnapshot()
	defer snap.Release()
	if snap.closed {
		return audit
	}

	type auditRef struct {
		VolID   uint16
		NodeKey uint64
		NodeID  uint32
	}
	refs := make([]auditRef, 0, e.LiveCount())
	snap.ForEachKey(func(volID uint16, nodeKey uint64, nodeID uint32) bool {
		refs = append(refs, auditRef{VolID: volID, NodeKey: nodeKey, NodeID: nodeID})
		return true
	})
	audit.Total = uint64(len(refs))
	if len(refs) == 0 {
		return audit
	}

	sort.Slice(refs, func(i, j int) bool {
		if refs[i].VolID != refs[j].VolID {
			return refs[i].VolID < refs[j].VolID
		}
		return refs[i].NodeKey < refs[j].NodeKey
	})

	audit.UniqueKeys = 1
	for i := 1; i < len(refs); i++ {
		if refs[i].VolID != refs[i-1].VolID || refs[i].NodeKey != refs[i-1].NodeKey {
			audit.UniqueKeys++
			continue
		}
		audit.SharedKeyRows++
		if len(audit.Samples) >= sampleLimit {
			continue
		}
		key := fmt.Sprintf("%d:%d", refs[i].VolID, refs[i].NodeKey)
		if n := len(audit.Samples); n > 0 && strings.HasPrefix(audit.Samples[n-1], key+" ") {
			continue
		}
		a, aerr := snap.ResolvePath(refs[i-1].NodeID)
		b, berr := snap.ResolvePath(refs[i].NodeID)
		if aerr != nil {
			a = "?"
		}
		if berr != nil {
			b = "?"
		}
		audit.Samples = append(audit.Samples, fmt.Sprintf("%s %s | %s", key, a, b))
	}
	return audit
}

// LookupLiveNodeIDs resolves filesystem keys to live NodeIDs inside one
// point-in-time snapshot. Unresolvable refs (deleted or never indexed) are
// skipped, so the result may be shorter than refs.
func (e *Engine) LookupLiveNodeIDs(refs []NodeKeyRef) []uint32 {
	if e == nil || len(refs) == 0 {
		return nil
	}
	snap := e.AcquireSnapshot()
	defer snap.Release()
	if snap.closed {
		return nil
	}
	out := make([]uint32, 0, len(refs))
	for _, ref := range refs {
		if id, ok := snap.LookupLiveNodeID(ref.VolID, ref.NodeKey); ok {
			out = append(out, id)
		}
	}
	return out
}

// LookupLiveNodeID resolves (volID, nodeKey) against this snapshot.
// Mounted read-only snapshot segments are excluded: their key indexes carry
// package-local placeholders, not filesystem keys.
func (s *Snapshot) LookupLiveNodeID(volID uint16, nodeKey uint64) (uint32, bool) {
	if s == nil || s.closed {
		return 0, false
	}
	if s.mem != nil {
		if slot, ok := s.mem.GetByKey(volID, nodeKey); ok {
			return s.mem.NodeIDAt(slot), true
		}
	}
	for i := len(s.segs) - 1; i >= 0; i-- {
		if i < s.l1Segs {
			ss := s.segs[i]
			nodeID, local, ok := ss.seg.LookupByKey(volID, nodeKey)
			if !ok {
				continue
			}
			if isBitSet(ss.delBits, ss.seg.meta.NodeCount, local) {
				continue
			}
			return nodeID, true
		}
	}
	return 0, false
}

// ForEachKey iterates live (volID, nodeKey, nodeID) entries in this snapshot.
// Mounted read-only snapshot segments are skipped: their keys are package-local
// placeholders, not filesystem keys.
func (s *Snapshot) ForEachKey(fn func(volID uint16, nodeKey uint64, nodeID uint32) bool) {
	if s == nil || s.closed {
		return
	}
	for i := 0; i < s.l1Segs; i++ {
		ss := s.segs[i]
		stopped := false
		ss.seg.ForEachKey(func(volID uint16, nodeKey uint64, nodeID uint32) bool {
			if !fn(volID, nodeKey, nodeID) {
				stopped = true
				return false
			}
			return true
		})
		if stopped {
			return
		}
	}
	if s.mem != nil {
		s.mem.ForEachKey(fn)
	}
}
