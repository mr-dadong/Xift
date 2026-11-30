package platform

import "os"

// StdHandleKind classifies how the parent process handed standard streams down.
type StdHandleKind int

const (
	// StdHandleInvalid means no usable handle is present.
	StdHandleInvalid StdHandleKind = iota
	// StdHandlePipe means the stream is a pipe owned by the parent, so the
	// inherited handle carries the result and must be kept untouched.
	StdHandlePipe
	// StdHandleFile means the stream is a disk handle. It may be a real file
	// redirection or a terminal emulator that renders through a file, and the
	// two cannot be told apart from the handle alone, so the console is
	// attached and the inherited handle kept as a fallback.
	StdHandleFile
	// StdHandleConsole means the stream is already a character device.
	StdHandleConsole
)

// consoleOps isolates the Windows console API so the decision logic can be
// tested without a real console.
type consoleOps struct {
	// KindOf reports how the parent handed standard output down.
	KindOf func() StdHandleKind
	// AttachParent attaches to the parent process console.
	AttachParent func() error
	// ConsoleFiles returns stdout and stderr bound to the attached console.
	ConsoleFiles func() (stdout, stderr *os.File)
}

// prepareStandardStreams decides where CLI output should go:
//
//   - a shell launch (double-click) never touches the console, so the GUI
//     subsystem absorbs the launch with no window at all;
//   - an inherited pipe is kept untouched, which preserves
//     `xift query | consumer`;
//   - disk handles and character devices both try the parent console first, so
//     a terminal launch stays visible from a GUI-subsystem image while a shell
//     that renders through a file keeps its fallback stream;
//   - a launch without any parent console degrades quietly to the inherited
//     handles.
func prepareStandardStreams(parentIsShell bool, ops consoleOps) (stdout, stderr *os.File) {
	if parentIsShell {
		return os.Stdout, os.Stderr
	}
	kind := StdHandleInvalid
	if ops.KindOf != nil {
		kind = ops.KindOf()
	}
	if kind == StdHandlePipe {
		return os.Stdout, os.Stderr
	}
	if kind == StdHandleInvalid || ops.AttachParent == nil {
		return os.Stdout, os.Stderr
	}
	if err := ops.AttachParent(); err != nil {
		return os.Stdout, os.Stderr
	}
	if ops.ConsoleFiles == nil {
		return os.Stdout, os.Stderr
	}
	consoleOut, consoleErr := ops.ConsoleFiles()
	if consoleOut != nil {
		stdout = consoleOut
	} else {
		stdout = os.Stdout
	}
	if consoleErr != nil {
		stderr = consoleErr
	} else {
		stderr = os.Stderr
	}
	return stdout, stderr
}

// PrepareStandardStreams wires the process standard streams for the current
// launch and returns the files the CLI should write to. It is a no-op on
// platforms without a Windows console model.
func PrepareStandardStreams(parentIsShell bool) (stdout, stderr *os.File) {
	return prepareStandardStreams(parentIsShell, platformConsoleOps())
}
