package main

import (
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf16"
)

// versionInfo describes the strings Windows shows in the file's Version tab.
type versionInfo struct {
	ProductName     string
	FileDescription string
	FileVersion     string
	ProductVersion  string
	CompanyName     string
	InternalName    string
	OriginalName    string
	Copyright       string
}

// numericVersion turns "0.2.0-dev" into four numbers for the fixed part.
func numericVersion(v string) [4]uint16 {
	var out [4]uint16
	v, _, _ = strings.Cut(v, "-")
	for i, part := range strings.SplitN(v, ".", 4) {
		n, _ := strconv.Atoi(part)
		out[i] = uint16(n)
	}
	return out
}

// encode writes a VS_VERSIONINFO resource.
func (v versionInfo) encode() []byte {
	num := numericVersion(v.FileVersion)
	fixed := make([]byte, 52)
	le := binary.LittleEndian
	le.PutUint32(fixed[0:], 0xFEEF04BD)                        // dwSignature
	le.PutUint32(fixed[4:], 0x00010000)                        // dwStrucVersion
	le.PutUint32(fixed[8:], uint32(num[0])<<16|uint32(num[1])) // dwFileVersionMS
	le.PutUint32(fixed[12:], uint32(num[2])<<16|uint32(num[3]))
	copy(fixed[16:24], fixed[8:16])      // dwProductVersion
	le.PutUint32(fixed[24:], 0x3F)       // dwFileFlagsMask
	le.PutUint32(fixed[32:], 0x00040004) // dwFileOS: VOS_NT_WINDOWS32
	le.PutUint32(fixed[36:], 1)          // dwFileType: VFT_APP

	var table []verNode
	for _, s := range [][2]string{
		{"CompanyName", v.CompanyName},
		{"FileDescription", v.FileDescription},
		{"FileVersion", v.FileVersion},
		{"InternalName", v.InternalName},
		{"LegalCopyright", v.Copyright},
		{"OriginalFilename", v.OriginalName},
		{"ProductName", v.ProductName},
		{"ProductVersion", v.ProductVersion},
	} {
		if s[1] == "" {
			continue
		}
		text := utf16Value(s[1])
		// Text nodes count their value in WCHARs, terminator included.
		table = append(table, verNode{
			key:      s[0],
			text:     true,
			value:    text,
			valueLen: len(text) / 2,
		})
	}
	// StringFileInfo holds the per-language string tables; VarFileInfo holds
	// the translation (language, code page). They are siblings under the root,
	// not nested: Windows rejects the block otherwise.
	stringTable := verNode{
		key:  "040904b0", // language 0x0409 (en-US), code page 1200 (Unicode)
		text: true,
		kids: table,
	}

	// The root node carries binary data, so its wType is 0; the string nodes
	// below it are text (wType 1).
	root := verNode{
		key:      "VS_VERSION_INFO",
		value:    fixed,
		valueLen: 52,
		kids: []verNode{
			{key: "StringFileInfo", text: true, kids: []verNode{stringTable}},
			{key: "VarFileInfo", text: true, kids: []verNode{
				{key: "Translation", value: le32(0x0409, 1200), valueLen: 4},
			}},
		},
	}
	return root.encode()
}

func utf16Value(s string) []byte {
	text := utf16.Encode([]rune(s + "\x00"))
	out := make([]byte, 2*len(text))
	for i, u := range text {
		binary.LittleEndian.PutUint16(out[2*i:], u)
	}
	return out
}

func le32(a, b uint16) []byte {
	out := make([]byte, 4)
	binary.LittleEndian.PutUint16(out[0:], a)
	binary.LittleEndian.PutUint16(out[2:], b)
	return out
}

// verNode is one node of the VS_VERSIONINFO tree.
//
// The layout is: wLength, wValueLength, wType, the UTF-16 key, padding to a
// four-byte boundary, the value, padding, then the children.
type verNode struct {
	key      string
	text     bool
	value    []byte
	valueLen int // in bytes for binary values, in characters for text
	kids     []verNode
}

func (n verNode) encode() []byte {
	b := make([]byte, 6)
	for _, u := range utf16.Encode([]rune(n.key + "\x00")) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	pad := func() {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	pad()
	b = append(b, n.value...)
	for _, kid := range n.kids {
		pad()
		b = append(b, kid.encode()...)
	}
	binary.LittleEndian.PutUint16(b[0:], uint16(len(b)))
	binary.LittleEndian.PutUint16(b[2:], uint16(n.valueLen))
	if n.text {
		binary.LittleEndian.PutUint16(b[4:], 1)
	}
	return b
}
