package sdk_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/pkg/sdk"
)

func TestPublicSurface(t *testing.T) {
	types := []reflect.Type{
		reflect.TypeOf(sdk.Options{}),
		reflect.TypeOf(sdk.FileRow{}),
		reflect.TypeOf(sdk.Highlight{}),
		reflect.TypeOf(sdk.SearchFilesRequest{}),
		reflect.TypeOf(sdk.SearchFilesResult{}),
		reflect.TypeOf(sdk.RecentFilesRequest{}),
		reflect.TypeOf(sdk.RecentFilesResult{}),
		reflect.TypeOf(sdk.SearchContentRequest{}),
		reflect.TypeOf(sdk.SearchContentResult{}),
		reflect.TypeOf(sdk.ContentHit{}),
		reflect.TypeOf(sdk.ContentMatch{}),
		reflect.TypeOf(sdk.DaemonStatus{}),
		reflect.TypeOf(sdk.RPCError{}),
		reflect.TypeOf(sdk.Client{}),
	}
	seen := make(map[reflect.Type]bool)
	for _, typ := range types {
		assertPublicType(t, typ, seen)
	}

	clientType := reflect.TypeOf((*sdk.Client)(nil))
	for i := 0; i < clientType.NumMethod(); i++ {
		m := clientType.Method(i)
		for j := 0; j < m.Type.NumIn(); j++ {
			assertPublicType(t, m.Type.In(j), seen)
		}
		for j := 0; j < m.Type.NumOut(); j++ {
			assertPublicType(t, m.Type.Out(j), seen)
		}
	}
}

func assertPublicType(t *testing.T, typ reflect.Type, seen map[reflect.Type]bool) {
	t.Helper()
	if typ == nil || seen[typ] {
		return
	}
	seen[typ] = true
	if pkg := typ.PkgPath(); strings.Contains(pkg, "/internal/") || strings.HasPrefix(pkg, "internal/") {
		t.Fatalf("exported API references internal type %s (%s)", typ, pkg)
	}
	switch typ.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		assertPublicType(t, typ.Elem(), seen)
	case reflect.Map:
		assertPublicType(t, typ.Key(), seen)
		assertPublicType(t, typ.Elem(), seen)
	case reflect.Chan:
		assertPublicType(t, typ.Elem(), seen)
	case reflect.Func:
		for i := 0; i < typ.NumIn(); i++ {
			assertPublicType(t, typ.In(i), seen)
		}
		for i := 0; i < typ.NumOut(); i++ {
			assertPublicType(t, typ.Out(i), seen)
		}
	case reflect.Struct:
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if !f.IsExported() {
				continue
			}
			assertPublicType(t, f.Type, seen)
		}
	case reflect.Interface:
		for i := 0; i < typ.NumMethod(); i++ {
			assertPublicType(t, typ.Method(i).Type, seen)
		}
	}
}

func TestRPCErrorMapping(t *testing.T) {
	parseErr := &sdk.RPCError{Code: uint16(ipc.ErrQueryParse), Message: "unterminated quote"}
	if !errors.Is(parseErr, sdk.ErrQueryParse) {
		t.Fatalf("query-parse RPC error does not map to ErrQueryParse: %v", parseErr)
	}
	if errors.Is(parseErr, sdk.ErrDaemonUnreachable) {
		t.Fatal("query-parse error must not map to ErrDaemonUnreachable")
	}
	wrapped := fmt.Errorf("search failed: %w", parseErr)
	if !errors.Is(wrapped, sdk.ErrQueryParse) {
		t.Fatal("wrapped RPC error lost its sentinel mapping")
	}
	internalErr := &sdk.RPCError{Code: uint16(ipc.ErrInternal), Message: "boom"}
	if errors.Is(internalErr, sdk.ErrQueryParse) {
		t.Fatal("internal error must not map to ErrQueryParse")
	}
	if got := internalErr.Error(); !strings.Contains(got, "boom") {
		t.Fatalf("RPCError message missing detail: %q", got)
	}
	unreachable := fmt.Errorf("dial failed: %w", sdk.ErrDaemonUnreachable)
	if !errors.Is(unreachable, sdk.ErrDaemonUnreachable) {
		t.Fatal("ErrDaemonUnreachable is not discoverable through wrapping")
	}
}

func TestDialUnreachable(t *testing.T) {
	ep := uniqueEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Now()
	_, err := sdk.Dial(ctx, sdk.Options{Endpoint: ep})
	if err == nil {
		t.Fatal("Dial succeeded without a daemon")
	}
	if !errors.Is(err, sdk.ErrDaemonUnreachable) {
		t.Fatalf("Dial error = %v, want ErrDaemonUnreachable", err)
	}
	if !strings.Contains(err.Error(), ep) {
		t.Fatalf("Dial error does not name the endpoint %q: %v", ep, err)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("Dial took %v, want fail-fast within 1.5s", elapsed)
	}
}

func TestDialAndConcurrentStatus(t *testing.T) {
	dataDir := t.TempDir()
	const files = 7
	seedIndex(t, dataDir, files)
	ep, stop := startDaemon(t, dataDir)
	defer stop()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := sdk.Dial(ctx, sdk.Options{Endpoint: ep})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	if client.DaemonPID() == 0 {
		t.Fatal("DaemonPID = 0 after a successful handshake")
	}

	const goroutines = 10
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				st, err := client.Status(ctx)
				if err != nil {
					errs <- err
					return
				}
				if st.LiveCount != files+1 { // seven files plus the root directory
					errs <- fmt.Errorf("LiveCount = %d, want %d", st.LiveCount, files+1)
					return
				}
				if st.ProtocolVersion == 0 {
					errs <- errors.New("ProtocolVersion = 0")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Status: %v", err)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := client.Status(ctx); err == nil {
		t.Fatal("Status succeeded on a closed client")
	}
}

func seedIndex(t *testing.T, dataDir string, files int) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, "repo", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("AppendDense root: %v", err)
	}
	for i := 0; i < files; i++ {
		name := fmt.Sprintf("file_%03d.go", i)
		if _, err := b.AppendDense(1, uint64(i+2), rootID, name, 0, 0, int64(i+1), int64(1_700_000_000+i)); err != nil {
			t.Fatalf("AppendDense %s: %v", name, err)
		}
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
}

func startDaemon(t *testing.T, dataDir string) (string, func()) {
	t.Helper()
	ep := uniqueEndpoint(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			OnReady:  func(string) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("daemon exited before ready: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("daemon did not become ready")
	}
	return ep, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("daemon shutdown: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("daemon did not stop")
		}
	}
}

func uniqueEndpoint(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return `\\.\pipe\xift-sdk-test-` + hex.EncodeToString(b[:])
	}
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "daemon.sock")
}

func TestSDKDependencyBoundary(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", `{{join .Imports "\n"}}`, ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	if strings.Contains(string(out), "internal/query") {
		t.Fatalf("pkg/sdk imports the query engine directly: %s", out)
	}
}
