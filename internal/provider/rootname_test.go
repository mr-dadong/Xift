package provider

import (
	"runtime"
	"testing"
)

// TestVolumeRootNodeName covers the platform-neutral contract: the returned
// name never carries a separator, nested roots keep their last element, and the
// filesystem root keeps "/".
func TestVolumeRootNodeName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`/`, "/"},
		{`/home/xu/data`, "data"},
		{`/home/xu/data/`, "data"},
		{`/var/lib`, "lib"},
	}
	for _, tc := range cases {
		if got := VolumeRootNodeName(tc.in); got != tc.want {
			t.Errorf("VolumeRootNodeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestVolumeRootNodeNameDriveRoots is Windows-only: filepath.VolumeName does not
// recognise drive letters elsewhere, so these inputs are meaningless on POSIX.
func TestVolumeRootNodeNameDriveRoots(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive-letter paths are Windows-only")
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
// alone and only a separator-bearing or relative form is repaired.
func TestVolumeRootNeedsHealOnlyForViolations(t *testing.T) {
	if VolumeRootNeedsHeal("data", `/home/xu/data`) {
		t.Error("a compliant POSIX root name must not need healing")
	}
	if !VolumeRootNeedsHeal("data/", `/home/xu/data`) {
		t.Error("a separator-bearing root name must be healed")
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
