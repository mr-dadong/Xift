package service

import (
	"context"
	"reflect"
	"runtime"
	"testing"
)

func TestBuildDaemonArgsIncludesServiceFlags(t *testing.T) {
	cfg := InstallConfig{
		DataDir:  `C:\Users\alice\AppData\Local\xift`,
		UserSID:  "S-1-5-21-100-200-300-1001",
		EnableL2: true,
	}
	got := BuildDaemonArgs(cfg)
	want := []string{
		"daemon",
		"--service",
		"--data-dir", `C:\Users\alice\AppData\Local\xift`,
		"--endpoint", `\\.\pipe\xift-daemon-S-1-5-21-100-200-300-1001`,
		"--allow-sid", "S-1-5-21-100-200-300-1001",
		"--l2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildDaemonArgs() = %v, want %v", got, want)
	}
}

func TestQueryStatusUnprivileged(t *testing.T) {
	info, err := QueryStatus()
	if runtime.GOOS != "windows" {
		if err != ErrUnsupported || info.State != StateUnsupported {
			t.Fatalf("non-windows QueryStatus = (%+v, %v), want (unsupported, ErrUnsupported)", info, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("unprivileged Windows QueryStatus failed: %v", err)
	}
	switch info.State {
	case StateNotInstalled, StateStopped, StateRunning:
	default:
		t.Fatalf("unexpected Windows service state: %q", info.State)
	}
}

func TestRunAsServiceInteractiveFallback(t *testing.T) {
	called := false
	err := RunAsService(context.Background(), func(ctx context.Context, _ func()) error {
		called = true
		return nil
	})
	if err != nil {
		t.Fatalf("RunAsService: %v", err)
	}
	if !called {
		t.Fatal("RunAsService did not execute callback in interactive mode")
	}
}
