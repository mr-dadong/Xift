package ui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

func TestThemeSourceForMode(t *testing.T) {
	cases := []struct {
		mode string
		want mygo.ThemeSource
	}{
		{settings.ThemeSystem, "system"},
		{settings.ThemeLight, "light"},
		{settings.ThemeDark, "dark"},
		{"", "system"},
		{"neon", "system"},
	}
	for _, c := range cases {
		if got := themeSourceForMode(c.mode); got != c.want {
			t.Errorf("themeSourceForMode(%q) = %q, want %q", c.mode, got, c.want)
		}
	}
}
