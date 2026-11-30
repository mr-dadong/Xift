package platform

import (
	"errors"
	"os"
	"testing"
)

// TestPrepareStandardStreamsShellLaunch verifies a double-click launch never
// touches the console: attaching would only recreate the window the GUI
// subsystem just avoided.
func TestPrepareStandardStreamsShellLaunch(t *testing.T) {
	attached := false
	kindCalled := false
	ops := consoleOps{
		KindOf: func() StdHandleKind {
			kindCalled = true
			return StdHandleConsole
		},
		AttachParent: func() error {
			attached = true
			return nil
		},
		ConsoleFiles: func() (*os.File, *os.File) {
			t.Fatal("ConsoleFiles must not be called for a shell launch")
			return nil, nil
		},
	}

	stdout, stderr := prepareStandardStreams(true, ops)
	if stdout != os.Stdout || stderr != os.Stderr {
		t.Errorf("shell launch returned non-default streams")
	}
	if kindCalled {
		t.Error("shell launch inspected standard handles")
	}
	if attached {
		t.Error("shell launch attached to the parent console")
	}
}

// TestPrepareStandardStreamsKeepsRedirectedHandles verifies pipes survive: the
// inherited handle is what the parent asked for and it must not be replaced.
func TestPrepareStandardStreamsKeepsRedirectedHandles(t *testing.T) {
	attached := false
	ops := consoleOps{
		KindOf: func() StdHandleKind { return StdHandlePipe },
		AttachParent: func() error {
			attached = true
			return nil
		},
		ConsoleFiles: func() (*os.File, *os.File) {
			t.Fatal("ConsoleFiles must not be called when handles are redirected")
			return nil, nil
		},
	}

	stdout, stderr := prepareStandardStreams(false, ops)
	if stdout != os.Stdout || stderr != os.Stderr {
		t.Error("redirected launch replaced inherited streams")
	}
	if attached {
		t.Error("redirected launch attached to the parent console")
	}
}

// TestPrepareStandardStreamsDiskHandleStillAttaches verifies a disk handle
// (which may be a terminal emulator rendering through a file) still tries the
// console, falling back to the inherited stream when the attach fails.
func TestPrepareStandardStreamsDiskHandleStillAttaches(t *testing.T) {
	t.Run("attach succeeds", func(t *testing.T) {
		f, err := os.CreateTemp(t.TempDir(), "console-out")
		if err != nil {
			t.Fatalf("create temp: %v", err)
		}
		f.Close()
		outFile, err := os.Open(f.Name())
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		defer outFile.Close()

		attached := false
		ops := consoleOps{
			KindOf:       func() StdHandleKind { return StdHandleFile },
			AttachParent: func() error { attached = true; return nil },
			ConsoleFiles: func() (*os.File, *os.File) { return outFile, nil },
		}
		stdout, _ := prepareStandardStreams(false, ops)
		if !attached {
			t.Fatal("disk-handle launch did not try the console")
		}
		if stdout != outFile {
			t.Error("stdout was not bound to the console")
		}
	})

	t.Run("attach fails keeps inherited stream", func(t *testing.T) {
		ops := consoleOps{
			KindOf:       func() StdHandleKind { return StdHandleFile },
			AttachParent: func() error { return errors.New("no console") },
			ConsoleFiles: func() (*os.File, *os.File) {
				t.Fatal("ConsoleFiles must not be called after a failed attach")
				return nil, nil
			},
		}
		stdout, stderr := prepareStandardStreams(false, ops)
		if stdout != os.Stdout || stderr != os.Stderr {
			t.Error("failed attach did not fall back to the inherited streams")
		}
	})
}

// TestPrepareStandardStreamsAttachesInteractiveConsole verifies a terminal
// launch reattaches so CLI output stays visible from a GUI-subsystem image.
func TestPrepareStandardStreamsAttachesInteractiveConsole(t *testing.T) {
	attached := false
	consoleOut, err := os.CreateTemp(t.TempDir(), "console-out")
	if err != nil {
		t.Fatalf("create temp: %v", err)
	}
	consoleOut.Close()
	consoleErr, err := os.CreateTemp(t.TempDir(), "console-err")
	if err != nil {
		t.Fatalf("create temp: %v", err)
	}
	consoleErr.Close()

	outFile, err := os.Open(consoleOut.Name())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer outFile.Close()
	errFile, err := os.Open(consoleErr.Name())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer errFile.Close()

	ops := consoleOps{
		KindOf:       func() StdHandleKind { return StdHandleConsole },
		AttachParent: func() error { attached = true; return nil },
		ConsoleFiles: func() (*os.File, *os.File) { return outFile, errFile },
	}

	stdout, stderr := prepareStandardStreams(false, ops)
	if !attached {
		t.Fatal("interactive launch did not attach to the parent console")
	}
	if stdout != outFile || stderr != errFile {
		t.Error("interactive launch did not switch to console-bound files")
	}
}

// TestPrepareStandardStreamsQuietDegrade verifies a launch without a parent
// console keeps working: no error surfaces, default streams are returned.
func TestPrepareStandardStreamsQuietDegrade(t *testing.T) {
	ops := consoleOps{
		KindOf:       func() StdHandleKind { return StdHandleInvalid },
		AttachParent: func() error { return errors.New("no parent console") },
		ConsoleFiles: func() (*os.File, *os.File) {
			t.Fatal("ConsoleFiles must not be called after a failed attach")
			return nil, nil
		},
	}

	stdout, stderr := prepareStandardStreams(false, ops)
	if stdout != os.Stdout || stderr != os.Stderr {
		t.Error("failed attach did not fall back to default streams")
	}
}

// TestPrepareStandardStreamsPartialConsoleFiles verifies a missing stderr
// handle does not drop stdout.
func TestPrepareStandardStreamsPartialConsoleFiles(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "console-out")
	if err != nil {
		t.Fatalf("create temp: %v", err)
	}
	f.Close()
	outFile, err := os.Open(f.Name())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer outFile.Close()

	ops := consoleOps{
		KindOf:       func() StdHandleKind { return StdHandleConsole },
		AttachParent: func() error { return nil },
		ConsoleFiles: func() (*os.File, *os.File) { return outFile, nil },
	}

	stdout, stderr := prepareStandardStreams(false, ops)
	if stdout != outFile {
		t.Error("stdout was not bound to the console")
	}
	if stderr != os.Stderr {
		t.Error("stderr fallback was not preserved")
	}
}

// TestPrepareStandardStreamsNilOpsKeepsDefaults verifies a platform without
// console operations (non-Windows) is a no-op.
func TestPrepareStandardStreamsNilOpsKeepsDefaults(t *testing.T) {
	stdout, stderr := prepareStandardStreams(false, consoleOps{})
	if stdout != os.Stdout || stderr != os.Stderr {
		t.Error("nil console operations changed the streams")
	}
}
