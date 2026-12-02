package desktop

import "github.com/mr-dadong/Xift/internal/service"

// ServiceBridge abstracts the optional Windows read-only MFT index service
// controls shown in Settings -> Index. Non-Windows platforms return
// service.StateUnsupported so the controls stay hidden.
type ServiceBridge interface {
	Status() service.StatusInfo
	CurrentUserSID() (string, error)
	InstallElevated(dataDir, userSID string) error
	UninstallElevated() error
}
