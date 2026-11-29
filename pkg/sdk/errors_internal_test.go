package sdk

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/mr-dadong/Xift/internal/ipc"
)

func TestErrorMapping(t *testing.T) {
	t.Run("rpc errors keep their code", func(t *testing.T) {
		err := mapError(&ipc.RPCError{Code: ipc.ErrQueryParse, Message: "bad syntax"})
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("error = %T %v, want *RPCError", err, err)
		}
		if !errors.Is(err, ErrQueryParse) {
			t.Fatalf("RPC query error lost ErrQueryParse mapping: %v", err)
		}
		if errors.Is(err, ErrDaemonUnreachable) {
			t.Fatal("RPC query error must not be classified as unreachable")
		}
	})

	for _, transportErr := range []error{net.ErrClosed, io.EOF, io.ErrUnexpectedEOF} {
		transportErr := transportErr
		t.Run("transport error "+transportErr.Error(), func(t *testing.T) {
			err := mapError(transportErr)
			if !errors.Is(err, ErrDaemonUnreachable) {
				t.Fatalf("mapError(%v) = %v, want ErrDaemonUnreachable", transportErr, err)
			}
			if !errors.Is(err, transportErr) {
				t.Fatalf("mapError(%v) lost the original cause: %v", transportErr, err)
			}
		})
	}

	t.Run("cancellation is preserved", func(t *testing.T) {
		err := mapError(context.Canceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if errors.Is(err, ErrDaemonUnreachable) {
			t.Fatal("cancellation must not be classified as unreachable")
		}
	})
}
