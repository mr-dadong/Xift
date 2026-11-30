// Package app embeds the application icon used by the window title bar and
// taskbar button.
//
// The executable file icon itself needs a Windows resource section, which this
// project does not build; SetIcon covers the window and taskbar surfaces.
package app

import _ "embed"

// Icon32PNG is the 32x32 application icon for title bars and standard-DPI taskbars.
//
//go:embed xift-32.png
var Icon32PNG []byte

// Icon128PNG is the 128x128 application icon for high-DPI taskbars.
//
//go:embed xift-128.png
var Icon128PNG []byte
