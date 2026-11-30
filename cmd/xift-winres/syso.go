package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
)

// Resource types written into the executable.
const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
)

// relocFor maps GOARCH to the COFF machine type and the relocation kind used
// for the resource data offsets.
var relocFor = map[string]struct {
	machine    uint16
	relocation uint16
}{
	"amd64": {0x8664, 0x0003}, // IMAGE_REL_AMD64_ADDR32NB
	"arm64": {0xAA64, 0x0002}, // IMAGE_REL_ARM64_ADDR32NB
	"386":   {0x014C, 0x0007}, // IMAGE_REL_I386_DIR32NB
}

// buildSyso assembles a COFF object holding the executable's resources.
//
// The Go linker links any .syso in the main package, which is how an
// executable gets an icon in Explorer and a version tab. This mirrors what
// `mygo build` does for MyGo apps; Xift builds with plain `go build`, so it
// generates the object itself to stay dependency-free and cross-platform.
func buildSyso(goarch string, images []icoImage, version versionInfo) ([]byte, error) {
	arch, ok := relocFor[goarch]
	if !ok {
		return nil, fmt.Errorf("winres: no Windows resources for %s", goarch)
	}

	res := map[uint16]map[uint16][]byte{
		rtVersion: {1: version.encode()},
	}
	if len(images) > 0 {
		icons := make(map[uint16][]byte, len(images))
		var group bytes.Buffer
		_ = binary.Write(&group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(images))})
		for i, img := range images {
			id := uint16(i + 1)
			icons[id] = img.data
			dim := byte(img.width)
			if img.width >= 256 {
				dim = 0
			}
			group.Write([]byte{dim, dim, 0, 0})
			_ = binary.Write(&group, binary.LittleEndian, [2]uint16{1, uint16(img.color)})
			_ = binary.Write(&group, binary.LittleEndian, uint32(len(img.data)))
			_ = binary.Write(&group, binary.LittleEndian, id)
		}
		res[rtIcon] = icons
		res[rtGroupIcon] = map[uint16][]byte{1: group.Bytes()}
	}

	return encodeResourceSection(arch.machine, arch.relocation, res)
}

// encodeResourceSection writes the three-level resource tree (type, id,
// language), the data entries, then the data, into a COFF object.
func encodeResourceSection(machine, relocation uint16, res map[uint16]map[uint16][]byte) ([]byte, error) {
	types := make([]uint16, 0, len(res))
	for t := range res {
		types = append(types, t)
	}
	slices.Sort(types)

	dirSize := func(n int) int { return 16 + 8*n }
	size := dirSize(len(types))
	count := 0
	for _, t := range types {
		size += dirSize(len(res[t])) + len(res[t])*dirSize(1)
		count += len(res[t])
	}
	entriesAt := size
	dataAt := entriesAt + 16*count

	raw := make([]byte, dataAt)
	le := binary.LittleEndian
	dir := func(at, n int) { le.PutUint16(raw[at+14:], uint16(n)) }
	var relocs []uint32
	var data bytes.Buffer

	dir(0, len(types))
	next := dirSize(len(types))
	entry := entriesAt
	for i, t := range types {
		le.PutUint32(raw[16+8*i:], uint32(t))
		le.PutUint32(raw[16+8*i+4:], uint32(next)|0x80000000)
		ids := make([]uint16, 0, len(res[t]))
		for id := range res[t] {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		idDir := next
		dir(idDir, len(ids))
		next += dirSize(len(ids))
		for j, id := range ids {
			le.PutUint32(raw[idDir+16+8*j:], uint32(id))
			le.PutUint32(raw[idDir+16+8*j+4:], uint32(next)|0x80000000)
			dir(next, 1)
			// Language 0x0409 (en-US) is what Explorer reads by default.
			le.PutUint32(raw[next+16:], 0x0409)
			le.PutUint32(raw[next+20:], uint32(entry))
			next += dirSize(1)

			for data.Len()%8 != 0 {
				data.WriteByte(0)
			}
			le.PutUint32(raw[entry:], uint32(dataAt+data.Len())) // OffsetToData
			le.PutUint32(raw[entry+4:], uint32(len(res[t][id])))
			relocs = append(relocs, uint32(entry))
			entry += 16
			data.Write(res[t][id])
		}
	}
	raw = append(raw, data.Bytes()...)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}

	var out bytes.Buffer
	const headerSize, sectionHeaderSize = 20, 40
	rawAt := headerSize + sectionHeaderSize
	relocAt := rawAt + len(raw)
	symbolsAt := relocAt + 10*len(relocs)
	_ = binary.Write(&out, le, struct {
		Machine, Sections                   uint16
		Time, Symbols, SymbolCount          uint32
		OptionalHeaderSize, Characteristics uint16
	}{machine, 1, 0, uint32(symbolsAt), 1, 0, 0})
	_ = binary.Write(&out, le, struct {
		Name                                        [8]byte
		VirtualSize, VirtualAddress, RawSize, RawAt uint32
		RelocAt, LineNumbersAt                      uint32
		Relocs, LineNumbers                         uint16
		Characteristics                             uint32
	}{[8]byte{'.', 'r', 's', 'r', 'c'}, 0, 0, uint32(len(raw)), uint32(rawAt), uint32(relocAt), 0, uint16(len(relocs)), 0, 0x40000040})
	out.Write(raw)
	for _, r := range relocs {
		_ = binary.Write(&out, le, r)         // VirtualAddress
		_ = binary.Write(&out, le, uint32(0)) // symbol 0: the section
		_ = binary.Write(&out, le, relocation)
	}
	// The section symbol, then an empty string table.
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0)) // Value
	_ = binary.Write(&out, le, uint16(1)) // SectionNumber
	_ = binary.Write(&out, le, uint16(0)) // Type
	out.Write([]byte{3, 0})               // IMAGE_SYM_CLASS_STATIC, no aux symbols
	_ = binary.Write(&out, le, uint32(4))
	return out.Bytes(), nil
}
