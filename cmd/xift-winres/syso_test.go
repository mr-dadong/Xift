package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func testVersion() versionInfo {
	return versionInfo{
		ProductName:     "Xift",
		FileDescription: "Xift",
		FileVersion:     "0.3.0",
		ProductVersion:  "0.3.0",
		CompanyName:     "Comoue",
		InternalName:    "xift.exe",
		OriginalName:    "xift.exe",
		Copyright:       "MIT",
	}
}

// TestBuildSysoLayout checks the COFF envelope: the machine type per arch and
// a single .rsrc section.
func TestBuildSysoLayout(t *testing.T) {
	images := []icoImage{
		{width: 16, height: 16, color: 32, data: []byte("a")},
		{width: 256, height: 256, color: 32, data: []byte("bb")},
	}
	cases := map[string]uint16{
		"amd64": 0x8664,
		"arm64": 0xAA64,
		"386":   0x014C,
	}
	for arch, wantMachine := range cases {
		t.Run(arch, func(t *testing.T) {
			syso, err := buildSyso(arch, images, testVersion())
			if err != nil {
				t.Fatalf("buildSyso: %v", err)
			}
			if got := binary.LittleEndian.Uint16(syso[0:2]); got != wantMachine {
				t.Errorf("machine = 0x%X, want 0x%X", got, wantMachine)
			}
			if got := binary.LittleEndian.Uint16(syso[2:4]); got != 1 {
				t.Errorf("sections = %d, want 1", got)
			}
			if name := syso[20:28]; string(name) != ".rsrc\x00\x00\x00" {
				t.Errorf("section name = %q", string(name))
			}
		})
	}
}

func TestBuildSysoRejectsUnknownArch(t *testing.T) {
	if _, err := buildSyso("riscv64", nil, testVersion()); err == nil {
		t.Fatal("buildSyso accepted an unsupported GOARCH")
	}
}

// TestBuildSysoEmbedsGroupIcon verifies the icon payload and its group
// directory reach the object, which is what Explorer reads.
func TestBuildSysoEmbedsGroupIcon(t *testing.T) {
	images := []icoImage{{width: 32, height: 32, color: 32, data: []byte("png")}}
	syso, err := buildSyso("amd64", images, testVersion())
	if err != nil {
		t.Fatalf("buildSyso: %v", err)
	}
	if !bytes.Contains(syso, []byte("png")) {
		t.Error("icon payload missing from the object")
	}
	// The group icon payload starts with 0,1,count as three uint16s.
	if !bytes.Contains(syso, []byte{0, 0, 1, 0, 1, 0}) {
		t.Error("RT_GROUP_ICON directory not found in the object")
	}
}

// TestVersionRootIsBinary guards the wType of the root node: Windows rejects
// the whole block when VS_VERSION_INFO declares itself as text.
func TestVersionRootIsBinary(t *testing.T) {
	b := testVersion().encode()
	if got := binary.LittleEndian.Uint16(b[2:4]); got != 52 {
		t.Errorf("root wValueLength = %d, want 52", got)
	}
	if got := binary.LittleEndian.Uint16(b[4:6]); got != 0 {
		t.Errorf("root wType = %d, want 0 (binary)", got)
	}
	if got := binary.LittleEndian.Uint16(b[0:2]); int(got) != len(b) {
		t.Errorf("root wLength = %d, want %d", got, len(b))
	}
}

func TestNumericVersion(t *testing.T) {
	cases := map[string][4]uint16{
		"0.3.0":          {0, 3, 0, 0},
		"1.2.3.4":        {1, 2, 3, 4},
		"0.2.0-dev":      {0, 2, 0, 0},
		"0.2.0-11-g1234": {0, 2, 0, 0},
		"dev":            {0, 0, 0, 0},
	}
	for in, want := range cases {
		if got := numericVersion(in); got != want {
			t.Errorf("numericVersion(%q) = %v, want %v", in, got, want)
		}
	}
}

// TestVersionStringNodesAreText checks that the string nodes declare
// themselves as text with a WCHAR count, which the Version tab reads.
func TestVersionStringNodesAreText(t *testing.T) {
	b := testVersion().encode()
	needle := utf16BytesOf("FileDescription")
	idx := bytes.Index(b, needle)
	if idx < 0 {
		t.Fatal("FileDescription key not found in the block")
	}
	hdr := idx - 6
	if hdr < 0 {
		t.Fatal("node header out of range")
	}
	if got := binary.LittleEndian.Uint16(b[hdr+4:]); got != 1 {
		t.Errorf("FileDescription wType = %d, want 1 (text)", got)
	}
	if got := binary.LittleEndian.Uint16(b[hdr+2:]); got == 0 {
		t.Error("FileDescription wValueLength = 0, want the WCHAR count")
	}
}

func utf16BytesOf(s string) []byte {
	out := make([]byte, 0, 2*len(s))
	for _, r := range s {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}
