package main

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	iconType     = 1
	iconDirEntry = 16
)

// icoImage is one image inside a Windows .ico file.
type icoImage struct {
	width  int
	height int
	color  int // bit depth, 32 for true colour
	data   []byte
}

// parseICO splits a .ico file into its images.
//
// The images are handed to Windows untouched: an .ico may hold PNG payloads
// (Vista and later) or DIB payloads, and both are valid RT_ICON data.
func parseICO(src []byte) ([]icoImage, error) {
	if len(src) < 6 {
		return nil, errors.New("ico: file too short")
	}
	reserved := binary.LittleEndian.Uint16(src[0:2])
	typ := binary.LittleEndian.Uint16(src[2:4])
	count := int(binary.LittleEndian.Uint16(src[4:6]))
	if reserved != 0 {
		return nil, errors.New("ico: bad reserved field")
	}
	if typ != iconType {
		return nil, fmt.Errorf("ico: type %d, want an icon", typ)
	}
	if count == 0 {
		return nil, errors.New("ico: no images")
	}
	if len(src) < 6+iconDirEntry*count {
		return nil, errors.New("ico: truncated directory")
	}

	images := make([]icoImage, 0, count)
	for i := 0; i < count; i++ {
		at := 6 + iconDirEntry*i
		entry := src[at : at+iconDirEntry]
		// A zero width or height encodes 256.
		w := int(entry[0])
		h := int(entry[1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		color := int(binary.LittleEndian.Uint16(entry[6:8]))
		size := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		if size <= 0 || offset < 0 || offset+size > len(src) {
			return nil, fmt.Errorf("ico: image %d is out of bounds", i)
		}
		images = append(images, icoImage{
			width:  w,
			height: h,
			color:  color,
			data:   src[offset : offset+size],
		})
	}
	return images, nil
}
