package version

import (
	"bytes"
	"encoding/json"
	"testing"
)

// withBuildValues pins the package variables for one test and restores them.
func withBuildValues(t *testing.T, v, c, d string) {
	t.Helper()
	oldV, oldC, oldD := Version, Commit, BuildDate
	Version, Commit, BuildDate = v, c, d
	t.Cleanup(func() {
		Version, Commit, BuildDate = oldV, oldC, oldD
	})
}

func TestPackageDefaults(t *testing.T) {
	if Version != "0.2.1-dev" || Commit != "none" || BuildDate != "unknown" {
		t.Fatalf("defaults = %q/%q/%q, want 0.2.1-dev/none/unknown", Version, Commit, BuildDate)
	}
}

func TestPrintWithInjectedValues(t *testing.T) {
	withBuildValues(t, "0.1.0", "abc1234", "2026-11-29T12:00:00Z")

	var buf bytes.Buffer
	Print(&buf, "xift")

	want := "xift version 0.1.0 (commit abc1234, built 2026-11-29T12:00:00Z)\n"
	if got := buf.String(); got != want {
		t.Fatalf("Print() = %q, want %q", got, want)
	}
}

func TestPrintDefaultsToDevelopmentBuild(t *testing.T) {
	withBuildValues(t, "0.1.0-dev", "none", "unknown")

	var buf bytes.Buffer
	Print(&buf, "xift-daemon")

	want := "xift-daemon version 0.1.0-dev (commit none, built unknown)\n"
	if got := buf.String(); got != want {
		t.Fatalf("Print() = %q, want %q", got, want)
	}
}

func TestCurrentReportsAllFields(t *testing.T) {
	withBuildValues(t, "0.1.0", "abc1234", "2026-11-29T12:00:00Z")

	info := Current("xift-ui")
	if info.Name != "xift-ui" || info.Version != "0.1.0" || info.Commit != "abc1234" || info.BuildDate != "2026-11-29T12:00:00Z" {
		t.Fatalf("Current() = %+v", info)
	}
}

func TestWriteJSONEmitsFourFields(t *testing.T) {
	withBuildValues(t, "0.1.0", "abc1234", "2026-11-29T12:00:00Z")

	var buf bytes.Buffer
	if err := WriteJSON(&buf, "xift"); err != nil {
		t.Fatalf("WriteJSON() error = %v", err)
	}

	var got map[string]string
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not a JSON object: %v (%q)", err, buf.String())
	}
	want := map[string]string{
		"name":       "xift",
		"version":    "0.1.0",
		"commit":     "abc1234",
		"build_date": "2026-11-29T12:00:00Z",
	}
	if len(got) != len(want) {
		t.Fatalf("JSON keys = %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("JSON[%q] = %q, want %q", k, got[k], v)
		}
	}
}
