package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// PE image subsystem values from the Windows PE/COFF specification.
const (
	subsystemWindowsGUI = 2
	subsystemWindowsCUI = 3
	// rtGroupIcon is the resource type Explorer reads for the app icon.
	rtGroupIcon = 14
)

// errNotPE reports that the file is not a PE image (for example an ELF or
// Mach-O release artifact), which the checker skips rather than fails.
var errNotPE = errors.New("not a PE image")

// readSubsystem parses MZ -> e_lfanew -> PE signature -> OptionalHeader.Subsystem.
func readSubsystem(r io.ReaderAt) (uint16, error) {
	dosHeader := make([]byte, 0x40)
	if _, err := r.ReadAt(dosHeader, 0); err != nil {
		return 0, errNotPE
	}
	if binary.LittleEndian.Uint16(dosHeader[0:2]) != 0x5A4D { // "MZ"
		return 0, errNotPE
	}
	peOffset := binary.LittleEndian.Uint32(dosHeader[0x3C:0x40])
	// COFF file header (20 bytes) + OptionalHeader up to and including the
	// Subsystem field at offset 68 (identical for PE32 and PE32+).
	header := make([]byte, 24+70)
	if _, err := r.ReadAt(header, int64(peOffset)); err != nil {
		return 0, errNotPE
	}
	if binary.LittleEndian.Uint32(header[0:4]) != 0x00004550 { // "PE\0\0"
		return 0, errNotPE
	}
	return binary.LittleEndian.Uint16(header[24+68 : 24+70]), nil
}

// checkSubsystem verifies the file's subsystem against want. A non-PE file
// reports skipped regardless of want so cross-platform release jobs can run
// the same command on every artifact.
func checkSubsystem(path, want string) (subsystem uint16, skipped bool, err error) {
	f, openErr := os.Open(path)
	if openErr != nil {
		return 0, false, openErr
	}
	defer f.Close()

	subsystem, err = readSubsystem(f)
	if errors.Is(err, errNotPE) {
		return 0, true, nil
	}
	if err != nil {
		return 0, false, err
	}

	wantValue, ok := map[string]uint16{
		"gui":     subsystemWindowsGUI,
		"console": subsystemWindowsCUI,
	}[want]
	if !ok {
		return subsystem, false, fmt.Errorf("unknown -want %q (want gui or console)", want)
	}
	if subsystem != wantValue {
		return subsystem, false, fmt.Errorf("subsystem=%d, want %d (%s)", subsystem, wantValue, want)
	}
	return subsystem, false, nil
}

func subsystemName(value uint16) string {
	switch value {
	case subsystemWindowsGUI:
		return "gui"
	case subsystemWindowsCUI:
		return "console"
	default:
		return "other"
	}
}

// hasIconResource reports whether the PE image carries an RT_GROUP_ICON
// resource, which is what Explorer reads for the executable's own icon.
func hasIconResource(r io.ReaderAt) (bool, error) {
	dosHeader := make([]byte, 0x40)
	if _, err := r.ReadAt(dosHeader, 0); err != nil {
		return false, errNotPE
	}
	if binary.LittleEndian.Uint16(dosHeader[0:2]) != 0x5A4D {
		return false, errNotPE
	}
	peOffset := binary.LittleEndian.Uint32(dosHeader[0x3C:0x40])

	coff := make([]byte, 24)
	if _, err := r.ReadAt(coff, int64(peOffset)); err != nil {
		return false, errNotPE
	}
	if binary.LittleEndian.Uint32(coff[0:4]) != 0x00004550 {
		return false, errNotPE
	}
	numSections := int(binary.LittleEndian.Uint16(coff[6:8]))
	optionalSize := int(binary.LittleEndian.Uint16(coff[20:22]))

	opt := make([]byte, optionalSize)
	if _, err := r.ReadAt(opt, int64(peOffset)+24); err != nil {
		return false, errNotPE
	}
	var dataDirAt int
	switch binary.LittleEndian.Uint16(opt[0:2]) {
	case 0x20B: // PE32+
		dataDirAt = 112
	case 0x10B: // PE32
		dataDirAt = 96
	default:
		return false, errNotPE
	}
	// Each data directory entry is 8 bytes: RVA then size.
	const dataDirEntry = 8
	if len(opt) < dataDirAt+dataDirEntry*3 {
		return false, errNotPE
	}
	// Resource table is data directory index 2.
	rsrcRVA := binary.LittleEndian.Uint32(opt[dataDirAt+dataDirEntry*2 : dataDirAt+dataDirEntry*2+4])
	rsrcSize := binary.LittleEndian.Uint32(opt[dataDirAt+dataDirEntry*2+4 : dataDirAt+dataDirEntry*2+8])
	if rsrcRVA == 0 || rsrcSize == 0 {
		return false, nil
	}

	sectionsAt := int64(peOffset) + 24 + int64(optionalSize)
	rsrcOffset := int64(-1)
	for i := 0; i < numSections; i++ {
		header := make([]byte, 40)
		if _, err := r.ReadAt(header, sectionsAt+int64(40*i)); err != nil {
			return false, errNotPE
		}
		virtualSize := binary.LittleEndian.Uint32(header[8:12])
		virtualAddr := binary.LittleEndian.Uint32(header[12:16])
		rawSize := binary.LittleEndian.Uint32(header[16:20])
		rawPtr := binary.LittleEndian.Uint32(header[20:24])
		size := virtualSize
		if rawSize < size {
			size = rawSize
		}
		if rsrcRVA >= virtualAddr && rsrcRVA < virtualAddr+size {
			rsrcOffset = int64(rawPtr) + int64(rsrcRVA-virtualAddr)
			break
		}
	}
	if rsrcOffset < 0 {
		return false, nil
	}

	// Walk the first level of the resource directory looking for type 14.
	dir := make([]byte, 16)
	if _, err := r.ReadAt(dir, rsrcOffset); err != nil {
		return false, errNotPE
	}
	named := int(binary.LittleEndian.Uint16(dir[12:14]))
	ids := int(binary.LittleEndian.Uint16(dir[14:16]))
	for i := 0; i < named+ids; i++ {
		entry := make([]byte, 8)
		if _, err := r.ReadAt(entry, rsrcOffset+16+int64(8*i)); err != nil {
			return false, errNotPE
		}
		// A directory entry is a 4-byte Name/Id field then a 4-byte offset.
		// For a numeric id the value is in the low 16 bits; the high bit of
		// the field marks a string name instead.
		if binary.LittleEndian.Uint32(entry[0:4])&0x80000000 != 0 {
			continue
		}
		if binary.LittleEndian.Uint16(entry[0:2]) == rtGroupIcon {
			return true, nil
		}
	}
	return false, nil
}

// checkIcon verifies the artifact carries an application icon.
func checkIcon(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	return hasIconResource(f)
}
