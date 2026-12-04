package desktop

import (
	"encoding/json"
	"io"

	"github.com/mr-dadong/Xift/internal/indexprogress"
)

// WorkerCommand is a JSON-line message sent from the zero-GPU tray supervisor
// to the on-demand MyGo window worker subprocess over stdin.
type WorkerCommand struct {
	Cmd      string   `json:"cmd"`
	Mode     string   `json:"mode,omitempty"`
	Query    string   `json:"query,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// Hotkey carries the binding in effect for the show command, the requested
	// combination for set-hotkey-request, and the outcome for set-hotkey.
	Hotkey string `json:"hotkey,omitempty"`
	// Error explains a rejected hotkey request or fast-index fallback reason.
	Error string `json:"error,omitempty"`
	// PromptFirstScan asks the worker to open the first-run indexing mode choice modal.
	PromptFirstScan bool `json:"prompt_first_scan,omitempty"`
	// FastIndexRunning reports whether a one-shot elevated MFT index build is active.
	FastIndexRunning bool `json:"fast_index_running,omitempty"`
	// FastProgress carries the elevated build's live progress. The child process
	// is opaque to us (no stdio across the UAC boundary), so the tray host
	// republishes what it polls from the build's progress file.
	FastProgress *indexprogress.Progress `json:"fast_progress,omitempty"`
}

// WorkerEvent is a JSON-line message sent from the MyGo window worker subprocess
// back to the tray supervisor over stdout.
type WorkerEvent struct {
	Evt       string `json:"evt"`
	PID       int    `json:"pid,omitempty"`
	Query     string `json:"query,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Created   uint64 `json:"created,omitempty"`
	Destroyed uint64 `json:"destroyed,omitempty"`
	Live      uint64 `json:"live,omitempty"`
	// Hotkey reports the binding in effect after a set-hotkey request.
	Hotkey string `json:"hotkey,omitempty"`
	// Theme reports the appearance the worker switched to, system/light/dark.
	Theme string `json:"theme,omitempty"`
	// Error carries why a set-hotkey request failed.
	Error string `json:"error,omitempty"`
}

// WriteJSONLine marshals v as a single newline-terminated JSON frame.
func WriteJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

func unmarshalJSONLine(line []byte, dst any) error {
	return json.Unmarshal(line, dst)
}
