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
