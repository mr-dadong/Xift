package platform

import "strings"

// terminalParents are process names that own an interactive terminal console.
// Launches from these keep their console output so command results and logs
// stay readable.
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

// shellParents are desktop shells. A launch from one is a double-click: it has
// no parent console to attach, so the process must stay window-free.
// Unknown parents are treated as terminals (attach, keep output) on the safe
// side: a failed attach degrades quietly.
var shellParents = map[string]bool{
	"explorer.exe": true,
}

// ShouldHideConsole reports whether a launcher parent process indicates a
// double-click style launch. Despite the historical name (the Windows host used
// to hide its console window) the predicate now decides whether the process may
// reattach to a parent console: a shell launch must not.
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
