package ipc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

// TestAdminWALStatus checks the wal.status admin operation reports the log size
// and rotation count with stable JSON field names.
func TestAdminWALStatus(t *testing.T) {
	store, err := storage.Open(t.TempDir(), storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	backend := NewQueryBackend(store, query.NewEngine(store))
	ctx := context.Background()

	before := store.WALBytes()
	out, err := backend.Admin(ctx, "wal.status", nil)
	if err != nil {
		t.Fatalf("wal.status: %v", err)
	}
	var st struct {
		WALBytes     *int64  `json:"wal_bytes"`
		WALRotations *uint64 `json:"wal_rotations"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		t.Fatalf("decode: %v (%s)", err, out)
	}
	if st.WALBytes == nil || st.WALRotations == nil {
		t.Fatalf("wal.status = %s, want both fields present", out)
	}
	if *st.WALBytes != before {
		t.Fatalf("wal_bytes = %d, want %d", *st.WALBytes, before)
	}

	// One applied batch moves the byte counter.
	if err := store.ApplyBatch([]storage.Mutation{{
		Op: storage.OpCreate, VolID: 1, NodeKey: 1, ParentKey: 0, Name: "root", Flags: storage.FlagDir,
	}}); err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}
	out, err = backend.Admin(ctx, "wal.status", nil)
	if err != nil {
		t.Fatalf("wal.status after write: %v", err)
	}
	if err := json.Unmarshal(out, &st); err != nil {
		t.Fatalf("decode: %v (%s)", err, out)
	}
	if *st.WALBytes <= before {
		t.Fatalf("wal_bytes did not move past %d: %d", before, *st.WALBytes)
	}
}

// TestAdminWALStatusWithoutEngine rejects the operation clearly when no storage
// engine is attached, without touching other operations.
func TestAdminWALStatusWithoutEngine(t *testing.T) {
	backend := NewQueryBackend(nil, nil)
	_, err := backend.Admin(context.Background(), "wal.status", nil)
	if err == nil {
		t.Fatal("wal.status with no engine must error")
	}
	rpcErr, ok := err.(*RPCError)
	if !ok || rpcErr.Code != ErrInternal {
		t.Fatalf("err = %v, want RPCError ErrInternal", err)
	}
}
