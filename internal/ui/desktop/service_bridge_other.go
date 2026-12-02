//go:build !windows

package desktop

import "github.com/mr-dadong/Xift/internal/service"

type unsupportedServiceBridge struct{}

func defaultServiceBridge(_ string) ServiceBridge {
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
