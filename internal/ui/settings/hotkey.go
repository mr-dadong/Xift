package settings

import (
	"strings"
	"unicode"
)

// modifiers maps accepted modifier spellings to their MyGo accelerator names.
var modifiers = map[string]string{
	"ctrl":    "Ctrl",
	"control": "Ctrl",
	"alt":     "Alt",
	"shift":   "Shift",
	"cmd":     "Cmd",
	"command": "Cmd",
	"meta":    "Cmd",
	"super":   "Cmd",
	"win":     "Cmd",
}

// namedKeys maps accepted key spellings to accelerator key names.
var namedKeys = map[string]string{
	"space":     "Space",
	"enter":     "Enter",
	"return":    "Enter",
	"tab":       "Tab",
	"escape":    "Escape",
	"esc":       "Escape",
	"up":        "Up",
	"down":      "Down",
	"left":      "Left",
	"right":     "Right",
	"home":      "Home",
	"end":       "End",
	"pageup":    "PageUp",
	"pagedown":  "PageDown",
	"insert":    "Insert",
	"delete":    "Delete",
	"backspace": "Backspace",
}

// ParseHotkey validates a human-typed combination and returns the accelerator
// string to register.
//
// Accepted form: one or more modifiers joined by "+" followed by exactly one
// key, for example "Ctrl+Alt+Space" or "ctrl+alt+k". A combination with no
// modifier, with more than one key, or with an unknown token is rejected so an
// invalid string never reaches the OS registration call.
func ParseHotkey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrEmptyHotkey
	}

	parts := strings.Split(trimmed, "+")
	tokens := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			return "", ErrMalformedHotkey
		}
		tokens = append(tokens, t)
	}
	if len(tokens) < 2 {
		return "", ErrMissingModifier
	}

	seen := make(map[string]bool)
	var mods []string
	key := ""
	for _, token := range tokens {
		if m, ok := modifiers[strings.ToLower(token)]; ok {
			if seen[m] {
				continue // duplicate modifier, collapse it
			}
			seen[m] = true
			mods = append(mods, m)
			continue
		}
		if key != "" {
			return "", ErrMultipleKeys
		}
		k, ok := resolveKey(token)
		if !ok {
			return "", ErrUnknownKey
		}
		key = k
	}
	if len(mods) == 0 {
		return "", ErrMissingModifier
	}
	if key == "" {
		return "", ErrMissingKey
	}

	// Canonical modifier order keeps persisted values stable and comparable.
	order := []string{"Ctrl", "Alt", "Shift", "Cmd"}
	ordered := make([]string, 0, len(mods))
	for _, name := range order {
		if seen[name] {
			ordered = append(ordered, name)
		}
	}
	return strings.Join(append(ordered, key), "+"), nil
}

// resolveKey accepts a named key or a single printable ASCII character.
func resolveKey(token string) (string, bool) {
	lower := strings.ToLower(token)
	if name, ok := namedKeys[lower]; ok {
		return name, true
	}
	runes := []rune(token)
	if len(runes) != 1 {
		return "", false
	}
	r := runes[0]
	// Only printable ASCII is safe to hand to the accelerator parser: anything
	// else (CJK, control characters, emoji) has no single-key meaning.
	if r <= ' ' || r > '~' {
		return "", false
	}
	if unicode.IsLetter(r) {
		return strings.ToUpper(string(r)), true
	}
	return string(r), true
}

// Validation errors, exported so the settings page can show a precise reason.
var (
	ErrEmptyHotkey     = errHotkey("settings: 快捷键不能为空")
	ErrMalformedHotkey = errHotkey("settings: 快捷键格式不正确")
	ErrMissingModifier = errHotkey("settings: 快捷键至少需要一个修饰键（Ctrl/Alt/Shift/Cmd）")
	ErrMultipleKeys    = errHotkey("settings: 快捷键只能包含一个主键")
	ErrUnknownKey      = errHotkey("settings: 无法识别的按键")
	ErrMissingKey      = errHotkey("settings: 快捷键缺少主键")
)

type errHotkey string

func (e errHotkey) Error() string { return string(e) }
