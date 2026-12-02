//go:build windows

package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
)

func TestWindowsOrdinaryDaemonHandoff(t *testing.T) {
	const endpointKey = "XIFT_TEST_HANDOFF_ENDPOINT"
	const dataDirKey = "XIFT_TEST_HANDOFF_DATA_DIR"
	if endpoint := os.Getenv(endpointKey); endpoint != "" {
		if err := Run(context.Background(), Config{
			DataDir: os.Getenv(dataDirKey), Endpoint: endpoint, AllowLocalShutdown: true,
		}); err != nil {
			t.Fatal(err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dataDir := t.TempDir()
	endpoint := fmt.Sprintf(`\\.\pipe\xift-handoff-%d-%d`, os.Getpid(), time.Now().UnixNano())
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsOrdinaryDaemonHandoff$")
	child.Env = append(os.Environ(), endpointKey+"="+endpoint, dataDirKey+"="+dataDir)
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			cancel()
			_ = child.Wait()
		}
	}()
	for {
		client, err := ipc.Dial(ctx, endpoint)
		if err == nil {
			_ = client.Close()
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("普通 Daemon 未就绪: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}

	if err := ipc.StopWindowsDaemon(ctx, endpoint); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{})
	reopenCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- Run(reopenCtx, Config{
			DataDir: dataDir, Endpoint: endpoint, OnReady: func(string) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("无法复用索引目录与端点: %v", err)
	case <-ctx.Done():
		t.Fatal("等待重开索引超时")
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("等待测试 Daemon 退出超时")
	}
}
