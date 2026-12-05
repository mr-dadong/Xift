package daemon

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// compensateBatch is how many scanned records are folded into the index per
// engine write. A batch holds the engine's write lock, so it is sized by how long
// a concurrent query may be made to wait rather than by throughput alone: 4096
// records measured 200-400ms of query latency while a compensation ran.
const compensateBatch = 1024

// compensatePause is how long the scan yields after each batch. ApplyBatch takes
// the write lock, so a step-shaped stream of batches starves readers; a short
// pause between them hands the lock back often enough that queries stay in the
// low hundreds of milliseconds instead of queueing behind the whole scan.
const compensatePause = 500 * time.Microsecond

// compensateVolume brings one volume's index back in line with the disk without
// ever making the volume look empty.
//
// The previous implementation tombstoned every row first and rescanned, which on
// a real index left the volume invisible for tens of seconds (measured: 45s on a
// 415k-node volume). Now the scan is streamed into the index as upserts -
// ApplyBatch reuses the node id of an existing key - and only the keys that
// existed before the scan but were not seen by it get tombstoned afterwards.
//
// The deletion set is "keys live before the scan minus keys the scan saw", not
// "keys live now minus seen": a file created while the scan was running is
// written by the live watch and is not in the pre-scan set, so it can never be
// mistaken for a ghost.
func (w *liveWatch) compensateVolume(ctx context.Context, vol provider.VolumeInfo, st *volumeWatchState) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	before := w.liveKeys(vol.VolID)

	var seen []uint64
	batch := make([]storage.Mutation, 0, compensateBatch)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := w.store.ApplyBatch(batch); err != nil {
			return err
		}
		batch = batch[:0]
		if compensatePause > 0 {
			// A plain sleep: the scan loop checks ctx on the next record, so a
			// cancelled daemon waits at most one pause longer, and no timer churn
			// accumulates over the thousands of batches a full volume produces.
			time.Sleep(compensatePause)
		}
		return nil
	}

	writer := provider.SegmentWriterFunc(func(rec provider.ScanRecord) error {
		seen = append(seen, rec.NodeKey)
		batch = append(batch, recordMutation(vol.VolID, rec))
		if len(batch) >= compensateBatch {
			return flush()
		}
		return nil
	})

	cursor, err := w.cfg.Provider.FullScan(ctx, vol, writer)
	if err != nil {
		// Nothing is tombstoned: the volume keeps its previous (complete) rows
		// and the caller retries.
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if len(seen) == 0 {
		// A full scan always emits at least the volume root. No records at all
		// means the provider failed silently; deleting the volume's rows on that
		// evidence would be the worst possible response.
		return fmt.Errorf("daemon: volume %d scan returned no records; refusing to tombstone", vol.VolID)
	}
	if !scanLooksComplete(len(before), len(seen)) {
		// The daemon is unprivileged, but the index it is validating may have been
		// built by the one-shot elevated MFT rebuild, which sees whole subtrees a
		// directory walk cannot reach. Tombstoning "indexed but not seen" would
		// then discard the better index in favour of the weaker scan. A collapse
		// this steep is evidence the scan is weaker, not that the files vanished:
		// keep every row (the upserts above already refreshed what it did reach)
		// and let the next privileged rebuild correct the rest.
		//
		// Returning nil keeps the watch subscription healthy; a privileged rebuild
		// is the only thing that can widen this scan's view.
	} else if err := w.tombstoneUnseen(vol.VolID, vol.RootKey, before, seen); err != nil {
		return err
	}
	st.setCursor(cursor)
	// A rebuilt volume must not be re-subscribed from the cursor the journal just
	// rejected, or the rebuild would repeat - this run and every later one. Zero
	// is skipped: on platforms without a journal FullScan returns 0 and writing
	// it would only reset a cursor that has no meaning there.
	if cursor != 0 {
		if err := w.store.SetVolumeCursor(storage.VolumeCursor{
			VolID:    vol.VolID,
			Cursor:   cursor,
			RootPath: vol.RootPath,
		}); err != nil {
			return err
		}
	}
	w.setResumeCursor(vol.VolID, cursor)
	return nil
}

// scanDropFloor is how many previously indexed keys may go unseen before the
// difference is treated as evidence of a weaker scan. Below it the gap is
// ordinary deletion; a real directory of a few thousand files can disappear and
// still be a normal volume.
const scanDropFloor = 10000

// scanLooksComplete reports whether a compensating scan saw enough of the keys
// the index already held to be trusted as a full view of the volume.
//
// A rebuild runs whatever collection path this process can reach. When the index
// came from the elevated MFT rebuild and this process only has a directory walk,
// the two differ by whole system subtrees, so "not seen" stops meaning "deleted".
// Refusing to tombstone a collapse this steep turns a silent mass deletion into a
// preserved index, and a privileged rebuild then repairs what the walk missed.
func scanLooksComplete(before, seen int) bool {
	if before <= 0 || seen >= before {
		return true
	}
	dropped := before - seen
	if dropped <= scanDropFloor {
		return true
	}
	// Deletion is only the likely story while the drop stays under 40%. Beyond
	// that, a weaker scan is the likelier explanation and the rows are kept:
	// wrongly deleting a directory costs the user a real result, while wrongly
	// keeping one costs a stale row until the next privileged rebuild.
	return dropped*5 <= before*2
}

// liveKeys returns every node key currently indexed for volID.
func (w *liveWatch) liveKeys(volID uint16) []uint64 {
	snap := w.store.AcquireSnapshot()
	defer snap.Release()
	keys := make([]uint64, 0, 1024)
	snap.ForEachKey(func(v uint16, nodeKey uint64, _ uint32) bool {
		if v == volID {
			keys = append(keys, nodeKey)
		}
		return true
	})
	return keys
}

// tombstoneUnseen removes the keys that were live before the scan but absent from
// what the scan observed - the entries that no longer exist on disk.
func (w *liveWatch) tombstoneUnseen(volID uint16, rootKey uint64, before, seen []uint64) error {
	if len(before) == 0 {
		return nil
	}
	if len(seen) > 0 {
		sort.Slice(seen, func(i, j int) bool { return seen[i] < seen[j] })
		seen = slices.Compact(seen)
	}
	ghosts := make([]uint64, 0, 64)
	for _, key := range before {
		if key == rootKey {
			// The volume root is the anchor every path rebuilds from; it is never
			// a ghost, even if a provider omits it from the scan stream.
			continue
		}
		if _, found := slices.BinarySearch(seen, key); !found {
			ghosts = append(ghosts, key)
		}
	}
	if len(ghosts) == 0 {
		return nil
	}
	return w.deleteKeys(volID, ghosts)
}

// recordMutation converts one scanned record into the upsert that folds it into
// the index.
func recordMutation(volID uint16, rec provider.ScanRecord) storage.Mutation {
	flags := rec.Flags
	if storage.HasNonASCII(rec.Name) {
		flags |= storage.FlagNonASCII
	}
	size := rec.Size
	if size < 0 {
		size = 0
	}
	return storage.Mutation{
		Op:        storage.OpCreate,
		VolID:     volID,
		NodeKey:   rec.NodeKey,
		ParentKey: rec.ParentKey,
		Name:      rec.Name,
		Flags:     flags,
		Size:      size,
		ModTime:   rec.ModTime,
	}
}
