package platform

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

// DefaultHotkey is the global shortcut that shows the main window. It avoids
// Alt+Space, which the Windows system window menu and popular launchers already
// claim, so registering it fails on most machines.
const DefaultHotkey = "Ctrl+Alt+Space"

// hotkeyDescription labels the binding in OS shortcut settings (Wayland portal).
const hotkeyDescription = "Xift Main Window"

// ErrInvalidPath is returned when a file operation is given an empty or non-absolute path.
var ErrInvalidPath = errors.New("platform: file operation requires a non-empty absolute local path")

// ShortcutBackend abstracts OS global shortcut registration.
type ShortcutBackend interface {
	Register(acc, description string, onKeys func(boundKeys string), fn func()) error
	UnregisterAll()
}

// TrayCallbacks defines the actions exposed by the system tray / menu bar icon.
type TrayCallbacks struct {
	OnShowMain func()
	OnQuit     func()
}

// TrayHandle represents a live OS tray icon that can be destroyed on exit.
type TrayHandle interface {
	Destroy()
}

// TrayBackend abstracts OS tray / menu bar creation.
type TrayBackend interface {
	Create(callbacks TrayCallbacks) (TrayHandle, error)
}

// ShellBackend abstracts ordinary-user file opening and folder reveal operations.
// Implementations MUST pass absPath as a single direct argument and NEVER invoke a shell command string.
type ShellBackend interface {
	OpenPath(absPath string) error
	ShowItemInFolder(absPath string) error
}

// Callbacks wires platform hotkey and tray events into the desktop App.
type Callbacks struct {
	OnShowMain        func()
	OnQuit            func()
	OnWarningsChanged func(warnings []string)
	// OnHotkeyChanged receives rebind requests coming from the window worker's
	// settings page; the host answers them in the worker protocol.
	OnHotkeyChanged func(acc string)
}

// Status reports the current state of the global shortcut, tray availability, and user warnings.
type Status struct {
	HotkeyBound     bool
	HotkeyKeys      string
	TrayAvailable   bool
	SessionProtocol string
	Warnings        []string
}

// Adapter coordinates the global hotkey, system tray, and ordinary-user file operations.
type Adapter struct {
	shortcuts ShortcutBackend
	tray      TrayBackend
	shell     ShellBackend

	mu            sync.Mutex
	trayHandle    TrayHandle
	status        Status
	boundAcc      string
	hotkeyWarn    string
	trayWarn      string
	onWarnChanged func([]string)
	onShowMain    func()
	initialHotkey string
}

// NewAdapter constructs the native OS desktop adapter for the current platform.
func NewAdapter() *Adapter {
	return newPlatformAdapter()
}

// NewAdapterWithBackends constructs an Adapter with injected backends for unit testing.
func NewAdapterWithBackends(sc ShortcutBackend, tray TrayBackend, shell ShellBackend) *Adapter {
	return &Adapter{
		shortcuts: sc,
		tray:      tray,
		shell:     shell,
	}
}

// Start registers the system tray and the global hotkey.
// Failures are reported honestly in Status without crashing or claiming success.
func (a *Adapter) Start(cb Callbacks) Status {
	a.mu.Lock()
	a.onWarnChanged = cb.OnWarningsChanged
	a.onShowMain = cb.OnShowMain
	a.hotkeyWarn = ""
	a.trayWarn = ""
	a.status = Status{
		SessionProtocol: detectSessionProtocol(),
	}
	a.mu.Unlock()

	if a.tray != nil {
		h, err := a.tray.Create(TrayCallbacks{
			OnShowMain: cb.OnShowMain,
			OnQuit:     cb.OnQuit,
		})
		a.mu.Lock()
		if err != nil {
			a.status.TrayAvailable = false
			a.trayWarn = fmt.Sprintf("系统托盘不可用（%v），已回退为窗口/快捷键入口", err)
		} else {
			a.trayHandle = h
			a.status.TrayAvailable = true
		}
		a.mu.Unlock()
	}

	if a.shortcuts != nil {
		initial := strings.TrimSpace(a.initialHotkey)
		if initial == "" {
			initial = DefaultHotkey
		}
		a.applyHotkey(initial)
	}

	a.mu.Lock()
	a.rebuildWarningsLocked()
	st := a.copyStatusLocked()
	a.mu.Unlock()
	return st
}

// SetInitialHotkey sets the binding Start registers. Call it before Start.
func (a *Adapter) SetInitialHotkey(acc string) {
	a.mu.Lock()
	a.initialHotkey = acc
	a.mu.Unlock()
}

// Hotkey returns the accelerator currently bound, if any.
func (a *Adapter) Hotkey() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.boundAcc
}

// SetHotkey binds acc as the global hotkey that shows the main window.
//
// The new combination is registered before the old one is released, so a
// rejection leaves the existing, working binding in place: users must never
// lose a usable shortcut because they tried an unavailable one.
func (a *Adapter) SetHotkey(acc string) error {
	if a.shortcuts == nil {
		return errors.New("platform: shortcut backend not configured")
	}
	trimmed := strings.TrimSpace(acc)
	if trimmed == "" {
		return errors.New("platform: 快捷键不能为空")
	}
	if err := a.applyHotkey(trimmed); err != nil {
		return err
	}
	return nil
}

// applyHotkey registers acc and updates Status. It returns the registration
// error, keeping the previous binding when registration fails.
func (a *Adapter) applyHotkey(acc string) error {
	a.mu.Lock()
	onKeys := a.boundAcc
	_ = onKeys
	showMain := a.onShowMain
	a.mu.Unlock()

	err := a.shortcuts.Register(acc, hotkeyDescription, func(bound string) {
		a.handleBoundKeys(acc, bound)
	}, showMain)

	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		// Keep whatever was bound before; only record why this attempt failed.
		a.status.HotkeyBound = a.boundAcc != ""
		a.status.HotkeyKeys = a.boundAcc
		a.hotkeyWarn = fmt.Sprintf("全局快捷键 %s 注册失败（%v）", acc, err)
		a.rebuildWarningsLocked()
		return err
	}

	a.boundAcc = acc
	a.status.HotkeyBound = true
	a.status.HotkeyKeys = acc
	a.hotkeyWarn = ""
	a.rebuildWarningsLocked()
	return nil
}

// handleBoundKeys records a deferred OS answer (Wayland portal) for the binding.
func (a *Adapter) handleBoundKeys(requested, bound string) {
	a.mu.Lock()
	if strings.TrimSpace(bound) == "" {
		a.status.HotkeyBound = false
		a.status.HotkeyKeys = ""
		a.boundAcc = ""
		a.hotkeyWarn = fmt.Sprintf("全局快捷键 %s 被桌面拒绝或未授权", requested)
	} else {
		a.status.HotkeyBound = true
		a.status.HotkeyKeys = bound
		a.boundAcc = bound
		a.hotkeyWarn = ""
	}
	a.rebuildWarningsLocked()
	warnings := append([]string(nil), a.status.Warnings...)
	cb := a.onWarnChanged
	a.mu.Unlock()

	if cb != nil {
		cb(warnings)
	}
}

func (a *Adapter) rebuildWarningsLocked() {
	// Hotkey conflicts are surfaced in the settings page, not as a banner over
	// the search area; only tray unavailability still earns a warning.
	var ws []string
	if a.trayWarn != "" {
		ws = append(ws, a.trayWarn)
	}
	a.status.Warnings = ws
}

func (a *Adapter) copyStatusLocked() Status {
	st := a.status
	st.Warnings = append([]string(nil), a.status.Warnings...)
	return st
}

// Status returns a consistent snapshot of the adapter's current state.
func (a *Adapter) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.copyStatusLocked()
}

// HotkeyWarning reports why the last hotkey binding attempt failed, if it did.
func (a *Adapter) HotkeyWarning() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hotkeyWarn
}

// Close unregisters global shortcuts and destroys the tray icon.
func (a *Adapter) Close() {
	if a.shortcuts != nil {
		a.shortcuts.UnregisterAll()
	}
	a.mu.Lock()
	h := a.trayHandle
	a.trayHandle = nil
	a.mu.Unlock()
	if h != nil {
		h.Destroy()
	}
}

// ValidateAbsolutePath verifies that p is a non-empty absolute local path with no NUL,
// quote, or newline characters that could break OS file-manager argument passing.
func ValidateAbsolutePath(p string) (string, error) {
	if p == "" || strings.ContainsAny(p, "\x00\r\n\"") {
		return "", ErrInvalidPath
	}
	if !filepath.IsAbs(p) {
		return "", ErrInvalidPath
	}
	return p, nil
}

// OpenFile opens absPath with the OS default application as a single direct argument.
func (a *Adapter) OpenFile(absPath string) error {
	clean, err := ValidateAbsolutePath(absPath)
	if err != nil {
		return err
	}
	if a.shell == nil {
		return errors.New("platform: shell backend not configured")
	}
	return a.shell.OpenPath(clean)
}

// RevealInFolder opens the OS file manager and highlights absPath as a single direct argument.
func (a *Adapter) RevealInFolder(absPath string) error {
	clean, err := ValidateAbsolutePath(absPath)
	if err != nil {
		return err
	}
	if a.shell == nil {
		return errors.New("platform: shell backend not configured")
	}
	return a.shell.ShowItemInFolder(clean)
}
