package platform

import "testing"

// TestShouldHideConsole verifies double-click (explorer) parents hide the
// console while terminals and unknown parents keep it (safe side).
func TestShouldHideConsole(t *testing.T) {
	cases := []struct {
		parent string
		want   bool
	}{
		{"explorer.exe", true},
		{`C:\Windows\explorer.exe`, true},
		{"EXPLORER.EXE", true},
		{"pwsh.exe", false},
		{"powershell.exe", false},
		{"cmd.exe", false},
		{"bash.exe", false},
		{"sh.exe", false},
		{"mintty.exe", false},
		{"WindowsTerminal.exe", false},
		{"conhost.exe", false},
		{"Code.exe", false},
		{"idea64.exe", false},
		{"some-launcher.exe", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := ShouldHideConsole(tc.parent); got != tc.want {
			t.Errorf("ShouldHideConsole(%q) = %v, want %v", tc.parent, got, tc.want)
		}
	}
}
