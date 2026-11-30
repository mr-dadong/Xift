package settings

import "testing"

func TestParseHotkeyAccepts(t *testing.T) {
	cases := map[string]string{
		"Ctrl+Alt+Space":     "Ctrl+Alt+Space",
		"ctrl+alt+space":     "Ctrl+Alt+Space",
		"  Ctrl + Alt + K  ": "Ctrl+Alt+K",
		"Alt+/":              "Alt+/",
		"Shift+Ctrl+1":       "Ctrl+Shift+1",
		"cmd+alt+p":          "Alt+Cmd+P",
		"Ctrl+Ctrl+Alt+T":    "Ctrl+Alt+T", // duplicate modifier collapses
		"Ctrl+Enter":         "Ctrl+Enter",
	}
	for in, want := range cases {
		got, err := ParseHotkey(in)
		if err != nil {
			t.Errorf("ParseHotkey(%q) returned error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseHotkey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseHotkeyRejects(t *testing.T) {
	cases := map[string]error{
		"":             ErrEmptyHotkey,
		"   ":          ErrEmptyHotkey,
		"Ctrl+Alt":     ErrMissingKey,
		"Space":        ErrMissingModifier,
		"Ctrl+Alt+A+B": ErrMultipleKeys,
		"Ctrl+Alt+F13": ErrUnknownKey,
		"Ctrl++A":      ErrMalformedHotkey,
		"Ctrl+Alt+中":   ErrUnknownKey,
	}
	for in, want := range cases {
		_, err := ParseHotkey(in)
		if err == nil {
			t.Errorf("ParseHotkey(%q) succeeded, want %v", in, want)
			continue
		}
		if err != want {
			t.Errorf("ParseHotkey(%q) = %v, want %v", in, err, want)
		}
	}
}

func TestParseHotkeyNormalizesOrder(t *testing.T) {
	a, err := ParseHotkey("Alt+Ctrl+Shift+X")
	if err != nil {
		t.Fatalf("ParseHotkey: %v", err)
	}
	b, err := ParseHotkey("Shift+Ctrl+Alt+X")
	if err != nil {
		t.Fatalf("ParseHotkey: %v", err)
	}
	if a != b {
		t.Errorf("modifier order changed the result: %q vs %q", a, b)
	}
	if a != "Ctrl+Alt+Shift+X" {
		t.Errorf("canonical order = %q, want Ctrl+Alt+Shift+X", a)
	}
}

func TestDefaultHotkeyIsValid(t *testing.T) {
	got, err := ParseHotkey(DefaultHotkey)
	if err != nil {
		t.Fatalf("default hotkey %q does not parse: %v", DefaultHotkey, err)
	}
	if got != DefaultHotkey {
		t.Errorf("default hotkey canonicalizes to %q, want %q", got, DefaultHotkey)
	}
}
