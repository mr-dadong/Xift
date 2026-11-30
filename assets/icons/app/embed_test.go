package app

import "testing"

// pngSignature is the 8-byte PNG file header.
var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}

// TestIconsArePNG guards the embedded assets: a truncated or missing file
// would make SetIcon fail silently at runtime.
func TestIconsArePNG(t *testing.T) {
	cases := map[string][]byte{
		"Icon32PNG":  Icon32PNG,
		"Icon128PNG": Icon128PNG,
	}
	for name, data := range cases {
		if len(data) < len(pngSignature) {
			t.Fatalf("%s is too short: %d bytes", name, len(data))
		}
		for i, want := range pngSignature {
			if data[i] != want {
				t.Fatalf("%s does not start with a PNG signature", name)
			}
		}
	}
}
