package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

// buildPE returns a minimal PE image whose OptionalHeader.Subsystem is value.
// Only the bytes readSubsystem touches are populated.
func buildPE(subsystem uint16) []byte {
	const peOffset = 0x80
	image := make([]byte, peOffset+24+70)
	binary.LittleEndian.PutUint16(image[0:2], 0x5A4D) // "MZ"
	binary.LittleEndian.PutUint32(image[0x3C:0x40], peOffset)
	binary.LittleEndian.PutUint32(image[peOffset:peOffset+4], 0x00004550) // "PE\0\0"
	binary.LittleEndian.PutUint16(image[peOffset+24+68:peOffset+24+70], subsystem)
	return image
}

func TestReadSubsystem(t *testing.T) {
	cases := []struct {
		name string
		pe   uint16
	}{
		{"gui", subsystemWindowsGUI},
		{"console", subsystemWindowsCUI},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readSubsystem(bytes.NewReader(buildPE(tc.pe)))
			if err != nil {
				t.Fatalf("readSubsystem: %v", err)
			}
			if got != tc.pe {
				t.Errorf("readSubsystem = %d, want %d", got, tc.pe)
			}
		})
	}
}

func TestReadSubsystemRejectsNonPE(t *testing.T) {
	cases := map[string][]byte{
		"elf":       append([]byte{0x7F, 'E', 'L', 'F'}, make([]byte, 0x100)...),
		"macho":     append([]byte{0xCF, 0xFA, 0xED, 0xFE}, make([]byte, 0x100)...),
		"mzOnly":    buildPE(0)[:0x40],
		"truncated": buildPE(0)[:0x90],
	}
	for name, image := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := readSubsystem(bytes.NewReader(image)); err == nil {
				t.Fatalf("readSubsystem accepted %s, want error", name)
			}
		})
	}
}

func TestCheckSubsystemSkipsNonPE(t *testing.T) {
	// Write a real temp file because checkSubsystem opens by path.
	path := t.TempDir() + "/artifact.elf"
	if err := writeFile(path, append([]byte{0x7F, 'E', 'L', 'F'}, make([]byte, 0x100)...)); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, skipped, err := checkSubsystem(path, "gui"); err != nil || !skipped {
		t.Fatalf("checkSubsystem(elf, gui) = skipped %v, err %v; want skipped true, err nil", skipped, err)
	}
	if _, skipped, err := checkSubsystem(path, "console"); err != nil || !skipped {
		t.Fatalf("checkSubsystem(elf, console) = skipped %v, err %v; want skipped true, err nil", skipped, err)
	}
}

func TestCheckSubsystemMatchesWant(t *testing.T) {
	dir := t.TempDir()
	guiPath := dir + "/gui.exe"
	conPath := dir + "/console.exe"
	if err := writeFile(guiPath, buildPE(subsystemWindowsGUI)); err != nil {
		t.Fatalf("write gui fixture: %v", err)
	}
	if err := writeFile(conPath, buildPE(subsystemWindowsCUI)); err != nil {
		t.Fatalf("write console fixture: %v", err)
	}

	if got, skipped, err := checkSubsystem(guiPath, "gui"); err != nil || skipped || got != subsystemWindowsGUI {
		t.Errorf("checkSubsystem(gui, gui) = %d, skipped %v, err %v", got, skipped, err)
	}
	if got, _, err := checkSubsystem(conPath, "gui"); err == nil {
		t.Errorf("checkSubsystem(console, gui) = %d, want mismatch error", got)
	}
	if got, _, err := checkSubsystem(conPath, "console"); err != nil || got != subsystemWindowsCUI {
		t.Errorf("checkSubsystem(console, console) = %d, err %v", got, err)
	}
}

func TestCheckSubsystemRejectsUnknownWant(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/gui.exe"
	if err := writeFile(path, buildPE(subsystemWindowsGUI)); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, _, err := checkSubsystem(path, "gpu"); err == nil {
		t.Fatal("checkSubsystem with -want gpu succeeded, want error")
	}
}

// writeFile creates a fixture file with content.
func writeFile(path string, content []byte) error {
	return os.WriteFile(path, content, 0o644)
}

// buildPEWithResource returns a minimal PE with a resource directory whose
// first level contains resourceType.
func buildPEWithResource(resourceType uint16) []byte {
	const (
		peOffset  = 0x80
		optSize   = 240
		rsrcRVA   = 0x3000
		sectionAt = peOffset + 24 + optSize
	)
	image := make([]byte, sectionAt+40+0x400)
	binary.LittleEndian.PutUint16(image[0:2], 0x5A4D)
	binary.LittleEndian.PutUint32(image[0x3C:0x40], peOffset)
	binary.LittleEndian.PutUint32(image[peOffset:peOffset+4], 0x00004550)
	binary.LittleEndian.PutUint16(image[peOffset+4:peOffset+6], 0x8664) // machine
	binary.LittleEndian.PutUint16(image[peOffset+6:peOffset+8], 1)      // sections
	binary.LittleEndian.PutUint16(image[peOffset+20:peOffset+22], optSize)

	opt := peOffset + 24
	binary.LittleEndian.PutUint16(image[opt:opt+2], 0x20B) // PE32+
	// Data directory index 2 = the resource table; 8 bytes per entry.
	binary.LittleEndian.PutUint32(image[opt+112+16:opt+112+20], rsrcRVA)
	binary.LittleEndian.PutUint32(image[opt+112+20:opt+112+24], 0x100)

	// One section mapping rsrcRVA to the file offset sectionAt+40.
	binary.LittleEndian.PutUint32(image[sectionAt+8:sectionAt+12], 0x100)    // VirtualSize
	binary.LittleEndian.PutUint32(image[sectionAt+12:sectionAt+16], rsrcRVA) // VirtualAddress
	binary.LittleEndian.PutUint32(image[sectionAt+16:sectionAt+20], 0x200)   // SizeOfRawData
	binary.LittleEndian.PutUint32(image[sectionAt+20:sectionAt+24], sectionAt+40)

	// Resource directory root: one numeric type entry.
	rsrc := sectionAt + 40
	binary.LittleEndian.PutUint16(image[rsrc+12:rsrc+14], 0) // named entries
	binary.LittleEndian.PutUint16(image[rsrc+14:rsrc+16], 1) // id entries
	binary.LittleEndian.PutUint32(image[rsrc+16:rsrc+20], uint32(resourceType))
	return image
}

func TestCheckIcon(t *testing.T) {
	cases := []struct {
		name string
		pe   []byte
		want bool
	}{
		{"group icon present", buildPEWithResource(rtGroupIcon), true},
		{"only version info", buildPEWithResource(16), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/artifact.exe"
			if err := writeFile(path, tc.pe); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			got, err := checkIcon(path)
			if err != nil {
				t.Fatalf("checkIcon: %v", err)
			}
			if got != tc.want {
				t.Errorf("checkIcon = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckIconSkipsNonPE(t *testing.T) {
	path := t.TempDir() + "/artifact.elf"
	if err := writeFile(path, append([]byte{0x7F, 'E', 'L', 'F'}, make([]byte, 0x100)...)); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := checkIcon(path); err == nil {
		t.Fatal("checkIcon accepted a non-PE file")
	}
}
