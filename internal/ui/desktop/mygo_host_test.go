package desktop

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestWindowOptionsBackgroundAvoidsFirstFrameFlash(t *testing.T) {
	opts := windowOptionsForMode(ModeMain, func(c *ui.Context) {})
	if !strings.Contains(opts.BackgroundColor, "light-dark(") {
		t.Fatalf("BackgroundColor = %q, want light-dark(...) so the first frame follows the appearance", opts.BackgroundColor)
	}
	if !strings.Contains(opts.BackgroundColor, "#f4f2ee") || !strings.Contains(opts.BackgroundColor, "#131312") {
		t.Errorf("BackgroundColor = %q, want the palette's light and dark window faces", opts.BackgroundColor)
	}
}
