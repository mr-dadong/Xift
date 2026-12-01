package provider

import (
	"runtime"
	"testing"
)

// TestVolumeRootNodeNamePosixRoots pins that a POSIX root stores the whole mount
// point. Keeping only the last element would drop the prefix of every path
// below it (`data/code/1panel` instead of `/home/xu/data/code/1panel`).
//
// The rule is decided from the path's shape, so this runs on every host.
func TestVolumeRootNodeNamePosixRoots(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`/`, "/"},
		{`/home/xu/data`, "/home/xu/data"},
		{`/home/xu/data/`, "/home/xu/data"},
		{`/var/lib`, "/var/lib"},
	}
	for _, tc := range cases {
		if got := VolumeRootNodeName(tc.in); got != tc.want {
			t.Errorf("VolumeRootNodeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestVolumeRootNodeNameDriveRoots pins that a Windows drive root stores the
// bare letter.
//
// Drive semantics come from filepath.VolumeName, which only recognises drive
// letters on Windows; the scanner never receives a drive path on POSIX either.
func TestVolumeRootNodeNameDriveRoots(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive-letter semantics come from filepath.VolumeName on Windows")
	}
	cases := []struct {
		in, want string
	}{
		{`D:\`, "D:"},
		{`D:`, "D:"},
		{`d:\`, "D:"},
		{`D:\work`, "work"},
	}
	for _, tc := range cases {
		if got := VolumeRootNodeName(tc.in); got != tc.want {
			t.Errorf("VolumeRootNodeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestVolumeRootNeedsHealOnlyForViolations pins that a compliant name is left
// alone and a violating one is repaired.
func TestVolumeRootNeedsHealOnlyForViolations(t *testing.T) {
	if VolumeRootNeedsHeal("/home/xu/data", `/home/xu/data`) {
		t.Error("a compliant POSIX root name must not need healing")
	}
	// Older builds stored only the last element, dropping the prefix.
	if !VolumeRootNeedsHeal("data", `/home/xu/data`) {
		t.Error("a truncated POSIX root name must be healed")
	}
	if runtime.GOOS != "windows" {
		return
	}
	if VolumeRootNeedsHeal("D:", `D:\`) {
		t.Error("a compliant root name must not need healing")
	}
	if !VolumeRootNeedsHeal(`D:\`, `D:\`) {
		t.Error(`D:\ must be healed`)
	}
	if !VolumeRootNeedsHeal("D:.", `D:`) {
		t.Error("D:. must be healed")
	}
}
