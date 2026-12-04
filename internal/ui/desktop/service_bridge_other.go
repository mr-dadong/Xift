//go:build !windows

package desktop

import "github.com/mr-dadong/Xift/internal/service"

type unsupportedServiceBridge struct{}

func defaultServiceBridge() ServiceBridge {
	return unsupportedServiceBridge{}
}

func (unsupportedServiceBridge) Status() service.StatusInfo {
	return service.StatusInfo{State: service.StateUnsupported}
}

func (unsupportedServiceBridge) CurrentUserSID() (string, error) {
	return "", service.ErrUnsupported
}

func (unsupportedServiceBridge) InstallElevated(_, _ string) error {
	return service.ErrUnsupported
}

func (unsupportedServiceBridge) UninstallElevated() error {
	return service.ErrUnsupported
}

// SupportsElevatedIndex reports whether this platform supports a one-shot
// UAC-elevated MFT index build.
func SupportsElevatedIndex() bool {
	return false
}

// RunElevatedIndex is only supported on Windows.
func RunElevatedIndex(_, _ string) error {
	return service.ErrUnsupported
}
