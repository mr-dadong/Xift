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
func Install(_ InstallConfig) error {
	return ErrUnsupported
}

// Uninstall is Windows-only.
func Uninstall() error {
	return ErrUnsupported
}

// RunAsService executes run directly on non-Windows platforms.
func RunAsService(ctx context.Context, run func(context.Context) error) error {
	return run(ctx)
}
