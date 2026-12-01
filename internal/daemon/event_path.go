package daemon

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// errNoParentPath reports that an event's parent node is not in the index, so
// no volume-relative path can be derived for it.
var errNoParentPath = errors.New("daemon: event parent not indexed")

// eventPathResolver derives a volume-relative path for kernel events that carry
// only a parent node key and a file name (the Windows USN shape). It is strictly
// read-only and works off a point-in-time snapshot per batch.
type eventPathResolver struct {
	store  *storage.Engine
	snap   *storage.Snapshot
	rootNm map[uint16]string
	// memo caches parent key -> resolved relative directory path within one
	// batch, so event storms in the same directory resolve their parent once.
	memo map[parentPathKey]string
}

type parentPathKey struct {
	volID uint16
	key   uint64
}

func newEventPathResolver(store *storage.Engine) *eventPathResolver {
	return &eventPathResolver{
		store:  store,
		rootNm: make(map[uint16]string),
		memo:   make(map[parentPathKey]string),
	}
}

// begin takes the snapshot a batch resolves against. resolve() must not be
// called before this, and end() must follow.
func (r *eventPathResolver) begin() {
	if r == nil || r.store == nil {
		return
	}
	if r.snap != nil {
		r.snap.Release()
	}
	r.snap = r.store.AcquireSnapshot()
	clear(r.memo)
}

// end releases the snapshot held for the batch.
func (r *eventPathResolver) end() {
	if r == nil || r.snap == nil {
		return
	}
	r.snap.Release()
	r.snap = nil
}

// relPath returns the volume-relative '/'-separated path of ev's post-event
// location. An event that already carries a path is returned unchanged: the
// event source is authoritative when it provides one.
func (r *eventPathResolver) relPath(vol provider.VolumeInfo, ev provider.FileEvent) (string, error) {
	if ev.RelPath != "" {
		return ev.RelPath, nil
	}
	if r == nil || r.snap == nil {
		return "", errors.New("daemon: event path resolver is not active")
	}

	// A delete names no post-event file; its path is the node's own pending path.
	if ev.Type == provider.EventDelete && ev.NodeKey != 0 {
		return r.resolveNode(vol, ev.NodeKey)
	}
	if ev.NewName == "" {
		return "", errors.New("daemon: event has neither path nor name")
	}

	// A cross-directory rename reports its destination parent separately.
	parentKey := ev.ParentKey
	if ev.Type == provider.EventRename && ev.NewParentKey != 0 {
		parentKey = ev.NewParentKey
	}

	dir, err := r.resolveDir(vol, parentKey)
	if err != nil {
		return "", err
	}
	if dir == "" {
		return ev.NewName, nil
	}
	return dir + "/" + ev.NewName, nil
}

// resolveDir returns the volume-relative directory path for parentKey. The
// volume root resolves to "".
func (r *eventPathResolver) resolveDir(vol provider.VolumeInfo, parentKey uint64) (string, error) {
	if parentKey == 0 || parentKey == vol.RootKey {
		return "", nil
	}
	mk := parentPathKey{volID: vol.VolID, key: parentKey}
	if p, ok := r.memo[mk]; ok {
		return p, nil
	}
	rel, err := r.resolveNode(vol, parentKey)
	if err != nil {
		return "", err
	}
	r.memo[mk] = rel
	return rel, nil
}

// resolveNode returns the volume-relative path of the live node with nodeKey.
func (r *eventPathResolver) resolveNode(vol provider.VolumeInfo, nodeKey uint64) (string, error) {
	nodeID, ok := r.snap.LookupLiveNodeID(vol.VolID, nodeKey)
	if !ok {
		return "", fmt.Errorf("%w: vol %d key %d", errNoParentPath, vol.VolID, nodeKey)
	}
	abs, err := r.snap.ResolvePathWithSep(nodeID, '/')
	if err != nil {
		return "", fmt.Errorf("%w: vol %d key %d", errNoParentPath, vol.VolID, nodeKey)
	}
	rel, ok := r.stripRoot(vol, abs)
	if !ok {
		return "", fmt.Errorf("daemon: resolved path %q does not start with volume root %q", abs, vol.RootPath)
	}
	return rel, nil
}

// stripRoot removes the volume root's node name from a reconstructed absolute
// path. Reconstructed paths are "root name + relative levels" joined by '/', so
// the root name (bare drive letter or full POSIX mount point) is the prefix.
func (r *eventPathResolver) stripRoot(vol provider.VolumeInfo, abs string) (string, bool) {
	rootName, ok := r.rootNm[vol.VolID]
	if !ok {
		rootName = provider.VolumeRootNodeName(vol.RootPath)
		r.rootNm[vol.VolID] = rootName
	}
	if rootName == "" {
		return "", false
	}
	if abs == rootName {
		return "", true
	}
	prefix := rootName + "/"
	if strings.HasPrefix(abs, prefix) {
		return abs[len(prefix):], true
	}
	return "", false
}
