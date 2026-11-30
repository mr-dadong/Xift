package ipc

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type fakeIndexAdmin struct{ status IndexStatus }

func (f fakeIndexAdmin) IndexStatus() IndexStatus { return f.status }

// TestIndexStatus verifies the index.status admin op returns the five-field
// first-scan state and stays available with no service attached.
func TestIndexStatus(t *testing.T) {
	backend := NewQueryBackend(nil, nil, WithIndexService(fakeIndexAdmin{status: IndexStatus{
		Scanning:      true,
		Done:          false,
		IndexedNodes:  12345,
		CurrentVolume: `D:\`,
		LastError:     "E:\\ denied",
	}}))
	ep := testUniqueEndpoint(t)
	ln, err := Listen(ep)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv := NewServer(backend, ServerOptions{})
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := Dial(ctx, ep)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()
	payload, err := cli.Admin(ctx, "index.status", nil)
	if err != nil {
		t.Fatalf("index.status: %v", err)
	}
	var got IndexStatus
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode: %v (%s)", err, payload)
	}
	if !got.Scanning || got.Done || got.IndexedNodes != 12345 || got.CurrentVolume != `D:\` || got.LastError != "E:\\ denied" {
		t.Fatalf("index status = %+v", got)
	}

	// No service attached: explicit idle response, not an error.
	backend2 := NewQueryBackend(nil, nil)
	ep2 := testUniqueEndpoint(t)
	ln2, err := Listen(ep2)
	if err != nil {
		t.Fatalf("Listen 2: %v", err)
	}
	srv2 := NewServer(backend2, ServerOptions{})
	go func() { _ = srv2.Serve(ln2) }()
	defer func() {
		c, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel2()
		_ = srv2.Shutdown(c)
	}()
	cli2, err := Dial(ctx, ep2)
	if err != nil {
		t.Fatalf("Dial 2: %v", err)
	}
	defer cli2.Close()
	payload, err = cli2.Admin(ctx, "index.status", nil)
	if err != nil {
		t.Fatalf("index.status without service: %v", err)
	}
	var idle IndexStatus
	if err := json.Unmarshal(payload, &idle); err != nil {
		t.Fatalf("decode 2: %v", err)
	}
	if idle.Scanning || idle.Done || idle.IndexedNodes != 0 || idle.CurrentVolume != "" || idle.LastError != "" {
		t.Fatalf("idle index status = %+v", idle)
	}
}
