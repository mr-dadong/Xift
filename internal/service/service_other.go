//go:build !windows

package service

import "context"

// CurrentUserSID is Windows-only.
func CurrentUserSID() (string, error) {
	return "", ErrUnsupported
}

// QueryStatus reports StateUnsupported on non-Windows platforms.
func QueryStatus() (StatusInfo, error) {
	return StatusInfo{State: StateUnsupported}, ErrUnsupported
}

// Install is Windows-only.
func Install(_ InstallConfig, _ func(context.Context, string) error) error {
	return ErrUnsupported
}

// Uninstall is Windows-only.
func Uninstall() error {
	return ErrUnsupported
}

// RunAsService executes run directly on non-Windows platforms.
func RunAsService(ctx context.Context, run func(context.Context, func()) error) error {
	return run(ctx, func() {})
}

func QueryEndpointStatus(_ string) (StatusInfo, error) {
	return QueryStatus()
}
