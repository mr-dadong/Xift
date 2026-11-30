package desktop

import (
	"os"
	"testing"

	"github.com/egoist/mygo"
)

// TestMain replaces the app-level appearance source with a recorder: the real
// one waits for the MyGo app loop, which unit tests never run.
func TestMain(m *testing.M) {
	setThemeSource = func(mygo.ThemeSource) {}
	os.Exit(m.Run())
}
