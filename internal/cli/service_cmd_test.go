package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mr-dadong/Xift/internal/service"
)

func TestServiceInstallCommandForwardsConfig(t *testing.T) {
	orig := serviceInstallFn
	defer func() { serviceInstallFn = orig }()

	var got service.InstallConfig
	serviceInstallFn = func(cfg service.InstallConfig) error {
		got = cfg
		return nil
	}

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{
		"service", "install",
		"--data-dir", `C:\Users\bob\AppData\Local\xift`,
		"--user-sid", "S-1-5-21-1-2-3-1001",
		"--l2",
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errBuf.String())
	}
	if got.DataDir != `C:\Users\bob\AppData\Local\xift` || got.UserSID != "S-1-5-21-1-2-3-1001" || !got.EnableL2 {
		t.Fatalf("forwarded cfg = %+v, unexpected values", got)
	}
}

func TestServiceStatusCommandJSON(t *testing.T) {
	orig := serviceStatusFn
	defer func() { serviceStatusFn = orig }()

	serviceStatusFn = func() (service.StatusInfo, error) {
		return service.StatusInfo{State: service.StateRunning, Installed: true, Running: true}, nil
	}

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"service", "status", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errBuf.String())
	}
	var parsed service.StatusInfo
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	if parsed.State != service.StateRunning || !parsed.Installed || !parsed.Running {
		t.Fatalf("parsed status = %+v, want running", parsed)
	}
}

func TestServiceUnknownSubcommandFails(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"service", "bogus"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errBuf.String(), "unknown subcommand") {
		t.Fatalf("stderr = %q, want unknown subcommand message", errBuf.String())
	}
}
