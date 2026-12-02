package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/service"
	"github.com/mr-dadong/Xift/internal/storage"
)

var (
	serviceInstallFn = func(cfg service.InstallConfig) error {
		return service.Install(cfg, ipc.StopWindowsDaemon)
	}
	serviceUninstallFn = service.Uninstall
	serviceStatusFn    = service.QueryStatus
)

func runService(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printServiceUsage(stdout)
		return 0
	}
	switch args[0] {
	case "install":
		return runServiceInstall(args[1:], stdout, stderr)
	case "uninstall":
		return runServiceUninstall(args[1:], stdout, stderr)
	case "status":
		return runServiceStatus(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "xift service: unknown subcommand %q\n", args[0])
		printServiceUsage(stderr)
		return 2
	}
}

func printServiceUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage:
  xift service install [--data-dir <dir>] [--user-sid <sid>] [--l2]
                                      Install & start the optional Windows read-only MFT index service
  xift service uninstall              Stop & remove the Windows read-only MFT index service
  xift service status [--json]        Query the Windows service status (no admin required)`)
}

func runServiceInstall(args []string, stdout, stderr io.Writer) int {
	var (
		dataDir  string
		userSID  string
		endpoint string
		enableL2 bool
	)
	fs := flag.NewFlagSet("xift service install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dataDir, "data-dir", storage.DefaultDataDir(), "target user index data directory")
	fs.StringVar(&userSID, "user-sid", "", "target Windows user SID authorized to connect")
	fs.StringVar(&endpoint, "endpoint", "", "optional Named Pipe endpoint override")
	fs.BoolVar(&enableL2, "l2", false, "enable whitelisted L2 content indexing in the service")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg := service.InstallConfig{
		DataDir:  dataDir,
		UserSID:  userSID,
		Endpoint: endpoint,
		EnableL2: enableL2,
	}
	if err := serviceInstallFn(cfg); err != nil {
		fmt.Fprintf(stderr, "xift service install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Installed and started %s (%s)\n", service.Name, service.DisplayName)
	return 0
}

func runServiceUninstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("xift service uninstall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if err := serviceUninstallFn(); err != nil {
		fmt.Fprintf(stderr, "xift service uninstall: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Uninstalled %s\n", service.Name)
	return 0
}

func runServiceStatus(args []string, stdout, stderr io.Writer) int {
	var asJSON bool
	fs := flag.NewFlagSet("xift service status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&asJSON, "json", false, "output JSON status")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	info, err := serviceStatusFn()
	if err != nil {
		fmt.Fprintf(stderr, "xift service status: %v\n", err)
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
		return 0
	}
	fmt.Fprintf(stdout, "service: %s\nstate: %s\n", service.Name, info.State)
	return 0
}
