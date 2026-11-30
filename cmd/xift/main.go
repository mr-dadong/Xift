package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/mr-dadong/Xift/internal/cli"
	"github.com/mr-dadong/Xift/internal/ui/platform"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// The Windows artifact is a GUI-subsystem image so a double-click never
	// opens a terminal. CLI runs still need their output, so reattach to the
	// parent console unless this launch came from a desktop shell (double-click)
	// or the parent already redirected the streams to a pipe or a file.
	stdout, stderr := platform.PrepareStandardStreams(platform.IsShellLaunch())
	os.Exit(cli.Run(ctx, os.Args[1:], stdout, stderr))
}
