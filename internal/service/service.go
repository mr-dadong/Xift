package service

import (
	"errors"
	"strings"
)

const (
	// Name is the Windows SCM service identifier.
	Name = "XiftIndexService"
	// DisplayName is shown in Windows Services (services.msc).
	DisplayName = "Xift Read-Only Index Service"
	// Description explains the read-only privilege boundary to administrators.
	Description = "Read-only NTFS MFT and USN Journal indexing service for Xift desktop search."
)

// ErrUnsupported is returned on platforms without a Windows SCM service.
var ErrUnsupported = errors.New("xift service is only supported on Windows")

// State reports the installation and runtime state of the Windows service.
type State string

const (
	StateUnsupported  State = "unsupported"
	StateUnknown      State = "unknown"
	StateNotInstalled State = "not_installed"
	StateStopped      State = "stopped"
	StateStarting     State = "starting"
	StateRunning      State = "running"
)

// StatusInfo summarizes the read-only SCM status of XiftIndexService.
type StatusInfo struct {
	State      State  `json:"state"`
	Installed  bool   `json:"installed"`
	Running    bool   `json:"running"`
	BinaryPath string `json:"binary_path,omitempty"`
}

// InstallConfig holds the per-user parameters baked into the installed service.
type InstallConfig struct {
	ExePath  string
	DataDir  string
	UserSID  string
	Endpoint string
	EnableL2 bool
}

// EndpointForUserSID returns the standard Windows per-user Named Pipe name.
func EndpointForUserSID(userSID string) string {
	sid := strings.TrimSpace(userSID)
	if sid == "" {
		return ""
	}
	return `\\.\pipe\xift-daemon-` + sid
}

// BuildDaemonArgs returns the exact CLI arguments passed to `xift.exe` when
// launched by Windows SCM.
func BuildDaemonArgs(cfg InstallConfig) []string {
	ep := strings.TrimSpace(cfg.Endpoint)
	if ep == "" && cfg.UserSID != "" {
		ep = EndpointForUserSID(cfg.UserSID)
	}
	args := []string{"daemon", "--service"}
	if cfg.DataDir != "" {
		args = append(args, "--data-dir", cfg.DataDir)
	}
	if ep != "" {
		args = append(args, "--endpoint", ep)
	}
	if cfg.UserSID != "" {
		args = append(args, "--allow-sid", cfg.UserSID)
	}
	if cfg.EnableL2 {
		args = append(args, "--l2")
	}
	return args
}
