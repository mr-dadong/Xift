package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sync"

	"github.com/mr-dadong/Xift/internal/mcp"
	"github.com/mr-dadong/Xift/pkg/sdk"
)

func runMCP(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("xift mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		transport string
		addr      string
		endpoint  string
	)
	fs.StringVar(&transport, "transport", "stdio", "MCP transport: stdio|sse|http")
	fs.StringVar(&addr, "addr", "127.0.0.1:7331", "loopback listen address for sse/http")
	fs.StringVar(&endpoint, "endpoint", "", "override the daemon IPC endpoint")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: xift mcp [--transport stdio|sse|http] [--addr 127.0.0.1:7331] [--endpoint <name>]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "xift mcp: unexpected arguments: %v\n", fs.Args())
		return 2
	}
	switch transport {
	case "stdio", "sse", "http":
	default:
		fmt.Fprintf(stderr, "xift mcp: unknown transport %q (expected stdio, sse, or http)\n", transport)
		return 2
	}

	srv := mcp.NewServer(mcp.WithBackend(newSDKBackend(endpoint)))
	if transport == "stdio" {
		if err := mcp.ServeStdio(ctx, srv, stdin, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "xift mcp: %v\n", err)
			return 1
		}
		return 0
	}

	tr, err := mcp.NewHTTPTransport(srv, addr, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "xift mcp: %v\n", err)
		return 1
	}
	defer tr.Close()
	fmt.Fprintf(stderr, "xift mcp: listening on http://%s (SSE /sse, Streamable HTTP /mcp)\n", tr.Addr())
	if err := tr.Serve(ctx); err != nil {
		fmt.Fprintf(stderr, "xift mcp: %v\n", err)
		return 1
	}
	return 0
}

// sdkBackend lazily connects to the daemon so the MCP server can start even
// when the daemon is not running yet.
type sdkBackend struct {
	endpoint string

	mu     sync.Mutex
	client *sdk.Client
}

func newSDKBackend(endpoint string) *sdkBackend {
	return &sdkBackend{endpoint: endpoint}
}

func (b *sdkBackend) SearchFiles(ctx context.Context, req sdk.SearchFilesRequest) (*sdk.SearchFilesResult, error) {
	client, err := b.conn(ctx)
	if err != nil {
		return nil, err
	}
	res, err := client.SearchFiles(ctx, req)
	b.resetOnLost(client, err)
	return res, err
}

func (b *sdkBackend) SearchContent(ctx context.Context, req sdk.SearchContentRequest) (*sdk.SearchContentResult, error) {
	client, err := b.conn(ctx)
	if err != nil {
		return nil, err
	}
	res, err := client.SearchContent(ctx, req)
	b.resetOnLost(client, err)
	return res, err
}

func (b *sdkBackend) RecentFiles(ctx context.Context, req sdk.RecentFilesRequest) (*sdk.RecentFilesResult, error) {
	client, err := b.conn(ctx)
	if err != nil {
		return nil, err
	}
	res, err := client.RecentFiles(ctx, req)
	b.resetOnLost(client, err)
	return res, err
}

func (b *sdkBackend) conn(ctx context.Context) (*sdk.Client, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client != nil {
		return b.client, nil
	}
	client, err := sdk.Dial(ctx, sdk.Options{Endpoint: b.endpoint, ClientName: "xift-mcp"})
	if err != nil {
		return nil, err
	}
	b.client = client
	return client, nil
}

func (b *sdkBackend) resetOnLost(client *sdk.Client, err error) {
	if err == nil || !errors.Is(err, sdk.ErrDaemonUnreachable) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client == client {
		_ = client.Close()
		b.client = nil
	}
}
