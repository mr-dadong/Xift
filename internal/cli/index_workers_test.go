package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// TestIndexWorkersFlag verifies `xift index --workers N` is accepted and the
// resolved concurrency is reported in --json so operators can see what ran.
// Zero falls back to the throughput-knee default.
func TestIndexWorkersFlag(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.go"), []byte("package a"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"explicit 12", []string{"--workers", "12"}, 12},
		{"default", nil, provider.ResolveWorkers(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			args := append([]string{"index", "--data-dir", dataDir, "--json"}, tc.args...)
			args = append(args, workspace)
			var out, errBuf bytes.Buffer
			if code := Run(context.Background(), args, &out, &errBuf); code != 0 {
				t.Fatalf("exit %d: %s", code, errBuf.String())
			}
			var stats IndexStats
			if err := json.Unmarshal(out.Bytes(), &stats); err != nil {
				t.Fatalf("unmarshal: %v (raw=%s)", err, out.String())
			}
			if stats.Workers != tc.want {
				t.Fatalf("workers = %d, want %d", stats.Workers, tc.want)
			}
		})
	}
}
