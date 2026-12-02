//go:build windows

package service

import (
	"context"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

func TestWindowsServiceReportsRunningOnlyAfterDaemonReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	startDaemon := make(chan struct{})
	requests := make(chan svc.ChangeRequest, 1)
	changes := make(chan svc.Status, 5)
	handler := scmHandler{
		parent: ctx,
		run: func(ctx context.Context, ready func()) error {
			select {
			case <-startDaemon:
				ready()
			case <-ctx.Done():
				return ctx.Err()
			}
			<-ctx.Done()
			return nil
		},
		errCh: make(chan error, 1),
	}
	go handler.Execute(nil, requests, changes)
	assertState := func(expected svc.State) {
		t.Helper()
		select {
		case current := <-changes:
			if current.State != expected {
				t.Fatalf("SCM 状态为 %v，预期 %v", current.State, expected)
			}
		case <-ctx.Done():
			t.Fatalf("等待 SCM 状态 %v 超时", expected)
		}
	}
	assertState(svc.StartPending)
	requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
	assertState(svc.StartPending)
	close(startDaemon)
	assertState(svc.Running)
	requests <- svc.ChangeRequest{Cmd: svc.Stop}
	assertState(svc.StopPending)
	select {
	case err := <-handler.errCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("等待 SCM 关停超时")
	}
}

func TestWindowsServiceReadsConfiguredEndpoint(t *testing.T) {
	const endpoint = `\\.\pipe\xift-endpoint-test`
	args := BuildDaemonArgs(InstallConfig{
		DataDir: `C:\Users\Test User\AppData\Local\Xift`,
		UserSID: "S-1-5-21-1-2-3-1001", Endpoint: endpoint, EnableL2: true,
	})
	command := windows.ComposeCommandLine(append([]string{`C:\Program Files\Xift\xift.exe`}, args...))
	got, err := configuredEndpoint(command)
	if err != nil || got != endpoint {
		t.Fatalf("注册端点 = %q, err = %v，预期 %q", got, err, endpoint)
	}
}
