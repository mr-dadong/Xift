package ipc

import (
	"encoding/json"
	"strings"
	"testing"
)

// The wire shape may only grow: an empty reason is omitted, a set reason appears,
// and every pre-existing field keeps its name and type.
func TestVolumeWatchStatusJSONShape(t *testing.T) {
	fresh := VolumeWatchStatus{VolID: 1, Root: "/", State: "watching", Cursor: 7}
	data, err := json.Marshal(fresh)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(data), "stale_reason") {
		t.Fatalf("empty stale_reason must be omitted: %s", data)
	}
	if strings.Contains(string(data), "compensated") {
		t.Fatalf("zero compensated must be omitted: %s", data)
	}
	for _, key := range []string{`"vol_id"`, `"root"`, `"state"`, `"cursor"`, `"rebuilt"`} {
		if !strings.Contains(string(data), key) {
			t.Fatalf("field %s missing from %s", key, data)
		}
	}

	stale := fresh
	stale.State = "stale"
	stale.StaleReason = "no_journal"
	stale.Compensated = 2
	data, err = json.Marshal(stale)
	if err != nil {
		t.Fatalf("marshal stale: %v", err)
	}
	if !strings.Contains(string(data), `"stale_reason":"no_journal"`) {
		t.Fatalf("stale_reason missing: %s", data)
	}
	if !strings.Contains(string(data), `"compensated":2`) {
		t.Fatalf("compensated missing: %s", data)
	}

	var round VolumeWatchStatus
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if round.StaleReason != "no_journal" || round.Compensated != 2 {
		t.Fatalf("round trip = %+v", round)
	}
}
