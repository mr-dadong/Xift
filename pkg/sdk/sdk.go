package sdk

import (
	"context"
	"fmt"
	"sync"

	"github.com/mr-dadong/Xift/internal/ipc"
)

// Client is a concurrency-safe connection to a running Xift daemon.
//
// The daemon permits one active query session per connection, so query calls
// are serialized per Client; protocol calls such as Status remain parallel.
type Client struct {
	ipc      *ipc.Client
	endpoint string

	queryMu sync.Mutex
}

// Dial connects to the daemon, verifies its peer identity, and completes the
// protocol handshake. Any failure is reported as ErrDaemonUnreachable.
func Dial(ctx context.Context, opts Options) (*Client, error) {
	endpoint := opts.Endpoint
	if endpoint == "" {
		ep, err := ipc.DefaultEndpoint()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDaemonUnreachable, err)
		}
		endpoint = ep
	}
	name := opts.ClientName
	if name == "" {
		name = "xift-sdk"
	}
	c, err := ipc.DialWithName(ctx, endpoint, name)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrDaemonUnreachable, endpoint, err)
	}
	return &Client{ipc: c, endpoint: endpoint}, nil
}

// Endpoint returns the daemon endpoint this client connected to.
func (c *Client) Endpoint() string {
	if c == nil {
		return ""
	}
	return c.endpoint
}

// DaemonPID returns the PID reported by the daemon during the handshake.
func (c *Client) DaemonPID() uint32 {
	if c == nil || c.ipc == nil {
		return 0
	}
	return c.ipc.DaemonPID()
}

// Close releases the connection and unblocks in-flight calls.
func (c *Client) Close() error {
	if c == nil || c.ipc == nil {
		return nil
	}
	return c.ipc.Close()
}

// Status reports daemon health and counters.
func (c *Client) Status(ctx context.Context) (*DaemonStatus, error) {
	if c == nil || c.ipc == nil {
		return nil, ErrDaemonUnreachable
	}
	reply, err := c.ipc.Status(ctx)
	if err != nil {
		return nil, mapError(err)
	}
	return &DaemonStatus{
		ProtocolVersion: reply.ProtocolVersion,
		LiveCount:       reply.LiveCount,
		ActiveSessions:  reply.ActiveSessions,
		RejectedConns:   reply.RejectedConns,
	}, nil
}
