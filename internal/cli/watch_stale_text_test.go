package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mr-dadong/Xift/internal/ipc"
)

func TestStatusTextShowsStaleReason(t *testing.T) {
	var buf bytes.Buffer
	writeWatchStatus(&buf, &ipc.WatchStatus{
		Enabled: true,
		Volumes: []ipc.VolumeWatchStatus{
			{VolID: 1, Root: "/", State: "stale", Cursor: 12, StaleReason: "no_journal"},
			{VolID: 2, Root: `C:\`, State: "watching", Cursor: 99},
		},
	})
	out := buf.String()
	if !strings.Contains(out, "stale: no_journal") {
		t.Fatalf("stale reason missing from output:\n%s", out)
	}
	if strings.Count(out, "stale:") != 1 {
		t.Fatalf("stale reason printed for a healthy volume:\n%s", out)
	}
	if !strings.Contains(out, "WatchVol 2:       watching (cursor 99)") {
		t.Fatalf("healthy volume line changed shape:\n%s", out)
	}
}

// An older daemon omits stale_reason entirely; the CLI must render exactly what
// it did before and never invent a reason.
func TestStatusTextWithoutStaleReasonField(t *testing.T) {
	payload := []byte(`{"enabled":true,"volumes":[{"vol_id":1,"root":"/","state":"watching","cursor":5,"rebuilt":0}]}`)
	var ws ipc.WatchStatus
	if err := json.Unmarshal(payload, &ws); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var buf bytes.Buffer
	writeWatchStatus(&buf, &ws)
	out := buf.String()
	if strings.Contains(out, "stale") {
		t.Fatalf("invented a stale reason from a payload without one:\n%s", out)
	}
	if !strings.Contains(out, "WatchVol 1:       watching (cursor 5)") {
		t.Fatalf("unexpected line:\n%s", out)
	}
}
