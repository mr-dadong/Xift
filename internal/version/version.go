// Package version exposes the build identity injected at link time.
//
// Release builds set the variables below with
//
//	-ldflags "-X github.com/mr-dadong/Xift/internal/version.Version=<v> ..."
//
// while local builds and `go install` keep the development defaults.
package version

import (
	"encoding/json"
	"fmt"
	"io"
)

// Version, Commit and BuildDate are overridden by the release pipeline.
var (
	Version   = "0.1.0-dev"
	Commit    = "none"
	BuildDate = "unknown"
)

// Info is the machine-readable build identity of one binary.
type Info struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
}

// Current returns the build identity for the named binary.
func Current(name string) Info {
	return Info{Name: name, Version: Version, Commit: Commit, BuildDate: BuildDate}
}

// Print writes the single-line human-readable form:
//
//	<name> version <version> (commit <commit>, built <buildDate>)
func Print(w io.Writer, name string) {
	info := Current(name)
	_, _ = fmt.Fprintf(w, "%s version %s (commit %s, built %s)\n", info.Name, info.Version, info.Commit, info.BuildDate)
}

// WriteJSON writes the machine-readable form.
func WriteJSON(w io.Writer, name string) error {
	return json.NewEncoder(w).Encode(Current(name))
}
