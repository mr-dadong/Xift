// Command xift-pecheck verifies the Windows PE subsystem of a built artifact.
//
// The release pipeline and the local build targets share this checker so a
// drifted build flag cannot silently ship a console-subsystem executable:
//
//	go run ./cmd/xift-pecheck -file dist/xift.exe -want gui
//
// Non-PE artifacts (ELF, Mach-O) are skipped with exit code 0 so the same
// command can run on every release leg.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	file := flag.String("file", "", "path to the artifact to inspect")
	want := flag.String("want", "gui", "expected subsystem: gui or console")
	flag.Parse()

	if *file == "" {
		fmt.Fprintln(os.Stderr, "xift-pecheck: -file is required")
		os.Exit(2)
	}

	subsystem, skipped, err := checkSubsystem(*file, *want)
	switch {
	case skipped:
		fmt.Printf("xift-pecheck: %s is not a PE image, skipped\n", *file)
		return
	case err != nil:
		fmt.Printf("xift-pecheck: %s subsystem=%d (%s)\n", *file, subsystem, subsystemName(subsystem))
		fmt.Fprintf(os.Stderr, "xift-pecheck: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("xift-pecheck: %s subsystem=%d (%s) ok\n", *file, subsystem, subsystemName(subsystem))
}
