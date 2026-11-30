package desktop

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/ui/settings"
)

func TestThemeModeDefaultsToSystemAndNormalizes(t *testing.T) {
	app := newTestAppForSettings(t)
	if got := app.ThemeMode(); got != settings.ThemeSystem {
		t.Errorf("default theme mode = %q, want system", got)
	}
	if got := app.ThemeModeForRender(); got != settings.ThemeSystem {
		t.Errorf("default render mode = %q, want system", got)
	}
	app.SetThemeMode("dark")
	if got := app.ThemeMode(); got != settings.ThemeDark {
		t.Errorf("theme mode = %q, want dark", got)
	}
	app.SetThemeMode("neon")
	if got := app.ThemeMode(); got != settings.ThemeSystem {
		t.Errorf("unknown mode = %q, want system", got)
	}
}
