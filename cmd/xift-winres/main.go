// Command xift-winres writes the Windows resource object (a .syso file) that
// gives the executable its icon, version tab and application manifest.
//
// Xift builds with plain `go build` rather than `mygo build`, so nothing else
// generates these resources. Keeping the generator in-tree means the release
// pipeline can produce the object on a Linux runner from the same sources,
// with no extra dependency and no Windows toolchain.
//
// Usage, from the repository root:
//
//	go run ./cmd/xift-winres -arch amd64 -out cmd/xift/rsrc_windows_amd64.syso
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	arch := flag.String("arch", "amd64", "target GOARCH: amd64, arm64 or 386")
	out := flag.String("out", "", "output .syso path (required)")
	icon := flag.String("icon", "assets/icons/xift.ico", "path to the .ico file")
	version := flag.String("version", "0.2.0-dev", "version string for the Version tab")
	flag.Parse()

	if *out == "" {
		fmt.Fprintln(os.Stderr, "xift-winres: -out is required")
		os.Exit(2)
	}

	src, err := os.ReadFile(*icon)
	if err != nil {
		fmt.Fprintf(os.Stderr, "xift-winres: read icon: %v\n", err)
		os.Exit(1)
	}
	images, err := parseICO(src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "xift-winres: %v\n", err)
		os.Exit(1)
	}

	syso, err := buildSyso(*arch, images, versionInfo{
		ProductName:     "Xift",
		FileDescription: "Xift 文件搜索",
		FileVersion:     *version,
		ProductVersion:  *version,
		CompanyName:     "Comoue",
		InternalName:    "xift.exe",
		OriginalName:    "xift.exe",
		Copyright:       "MIT License",
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "xift-winres: %v\n", err)
		os.Exit(1)
	}

	if err := os.WriteFile(*out, syso, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "xift-winres: write %s: %v\n", *out, err)
		os.Exit(1)
	}
	fmt.Printf("xift-winres: %s (%d icons, %d bytes)\n", *out, len(images), len(syso))
}
