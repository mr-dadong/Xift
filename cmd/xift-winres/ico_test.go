package main

import (
	"encoding/binary"
	"os"
	"testing"
)

// TestParseICOAggregate reads the shipped icon and checks every image.
func TestParseICOAggregate(t *testing.T) {
	src, err := os.ReadFile("../../assets/icons/xift.ico")
	if err != nil {
		t.Fatalf("read icon: %v", err)
	}
	images, err := parseICO(src)
	if err != nil {
		t.Fatalf("parseICO: %v", err)
	}
	if len(images) == 0 {
		t.Fatal("no images parsed")
	}
	sizes := map[int]bool{}
	for i, img := range images {
		if len(img.data) == 0 {
			t.Errorf("image %d has no data", i)
		}
		if img.width <= 0 || img.height <= 0 {
			t.Errorf("image %d has invalid size %dx%d", i, img.width, img.height)
		}
		sizes[img.width] = true
	}
	for _, want := range []int{16, 32, 48, 256} {
		if !sizes[want] {
			t.Errorf("icon is missing the %dpx image", want)
		}
	}
}

func TestParseICORejectsGarbage(t *testing.T) {
	cases := map[string][]byte{
		"too short":     {1, 2, 3},
		"bad type":      buildICO(2, nil),
		"no images":     buildICO(1, nil),
		"out of bounds": buildICO(1, [][2]uint32{{0, 1000}}),
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseICO(src); err == nil {
				t.Fatalf("parseICO accepted %s", name)
			}
		})
	}
}

// buildICO assembles a minimal icon container with the given entries
// (size, offset) and a 4-byte payload, for negative tests.
func buildICO(typ uint16, entries [][2]uint32) []byte {
	out := make([]byte, 6+16*len(entries)+4)
	binary.LittleEndian.PutUint16(out[2:4], typ)
	binary.LittleEndian.PutUint16(out[4:6], uint16(len(entries)))
	for i, e := range entries {
		at := 6 + 16*i
		out[at] = 16 // width
		out[at+1] = 16
		binary.LittleEndian.PutUint32(out[at+8:], e[0])
		binary.LittleEndian.PutUint32(out[at+12:], e[1])
	}
	return out
}
