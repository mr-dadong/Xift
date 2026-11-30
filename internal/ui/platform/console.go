package platform

import "strings"

// terminalParents are process names that own an interactive terminal console.
// Launches from these keep the console visible so logs stay readable and the
// user's terminal window is never hidden.
var terminalParents = map[string]bool{
	"pwsh.exe":            true,
	"powershell.exe":      true,
	"cmd.exe":             true,
	"bash.exe":            true,
	"sh.exe":              true,
	"zsh.exe":             true,
	"fish.exe":            true,
	"mintty.exe":          true,
	"windowsterminal.exe": true,
	"conhost.exe":         true,
	"openconsole.exe":     true,
	"wt.exe":              true,
	"code.exe":            true,
	"code - insiders.exe": true,
	"idea64.exe":          true,
	"goland64.exe":        true,
	"webstorm64.exe":      true,
}

// shellParents are desktop shells whose double-click launches get a hidden
// console. Unknown parents are treated as terminals (keep) on the safe side.
var shellParents = map[string]bool{
	"explorer.exe": true,
}

// ShouldHideConsole reports whether a launcher parent process indicates a
// double-click style launch that should hide the host's console window.
func ShouldHideConsole(parentName string) bool {
	base := strings.ToLower(strings.TrimSpace(parentName))
	// Normalize both separators so Windows paths classify correctly on any host.
	base = strings.ReplaceAll(base, `\`, "/")
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	if base == "" {
		return false
	}
	if terminalParents[base] {
		return false
	}
	return shellParents[base]
}
