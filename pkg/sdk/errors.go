package sdk

import (
	"context"
	"errors"
	"fmt"

	"github.com/mr-dadong/Xift/internal/ipc"
)

var (
	// ErrDaemonUnreachable reports that the daemon could not be reached,
	// refused the connection, or failed the handshake.
	ErrDaemonUnreachable = errors.New("sdk: daemon unreachable")
	// ErrQueryParse reports that the daemon rejected the query syntax.
	ErrQueryParse = errors.New("sdk: query parse error")
	// ErrContentUnavailable reports that no L2 content index is configured.
	ErrContentUnavailable = errors.New("sdk: content index unavailable")
)

// RPCError is a structured error returned by the daemon.
type RPCError struct {
	Code    uint16
	Message string
}

func (e *RPCError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return fmt.Sprintf("sdk: rpc %s", rpcCodeName(e.Code))
	}
	return fmt.Sprintf("sdk: rpc %s: %s", rpcCodeName(e.Code), e.Message)
}

// Is lets errors.Is classify daemon errors by their protocol code.
func (e *RPCError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case ErrQueryParse:
		return e.Code == uint16(ipc.ErrQueryParse)
	case ErrContentUnavailable:
		return false
	default:
		return false
	}
}

func rpcCodeName(code uint16) string {
	switch ipc.ErrCode(code) {
	case ipc.ErrBadRequest:
		return "BadRequest"
	case ipc.ErrVersionMismatch:
		return "VersionMismatch"
	case ipc.ErrQueryParse:
		return "QueryParse"
	case ipc.ErrCanceled:
		return "Canceled"
	case ipc.ErrStaleSession:
		return "StaleSession"
	case ipc.ErrBusy:
		return "Busy"
	case ipc.ErrInternal:
		return "Internal"
	default:
		return fmt.Sprintf("Code(%d)", code)
	}
}

// mapError converts daemon RPC errors into the SDK's typed error. Context
// cancellation is preserved, and every other non-RPC error is a transport or
// protocol failure, which callers treat as an unreachable daemon so they can
// reconnect.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var rpcErr *ipc.RPCError
	if errors.As(err, &rpcErr) {
		return &RPCError{Code: uint16(rpcErr.Code), Message: rpcErr.Message}
	}
	return fmt.Errorf("%w: %v", ErrDaemonUnreachable, err)
}
