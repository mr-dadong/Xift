package desktop

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

var (
	colorEase  = ui.ElementTransition{Colors: true, Shadows: true, Duration: 160 * time.Millisecond}
	snappyAnim = ui.Snappy
	bannerAnim = ui.ElementTransition{
		Duration: 180 * time.Millisecond,
		Enter:    &ui.Motion{Opacity: 0, Collapse: true},
		Exit:     &ui.Motion{Opacity: 0, Collapse: true},
	}
	cardMotion = ui.ElementTransition{
		Animation: &snappyAnim,
		Position:  true,
		Enter:     &ui.Motion{Y: 14, Opacity: 0, Scale: 0.98},
		Exit:      &ui.Motion{Opacity: 0, Scale: 0.98},
	}
	previewMotion = ui.ElementTransition{
		Animation: &snappyAnim,
		Enter:     &ui.Motion{X: 28, Opacity: 0, Collapse: true},
		Exit:      &ui.Motion{X: 24, Opacity: 0, Collapse: true},
	}
	modalPanelMotion = ui.ElementTransition{
		Animation: &snappyAnim,
		Position:  true,
		Enter:     &ui.Motion{Y: 12, Scale: 0.96, Opacity: 0},
		Exit:      &ui.Motion{Y: 8, Scale: 0.97, Opacity: 0},
	}
	numericRoll = ui.ContentTransition{Numeric: true}
)

func staggeredCardMotion(delay time.Duration) ui.ElementTransition {
	anim := ui.Snappy
	anim.Delay = delay
	return ui.ElementTransition{
		Animation: &anim,
		Position:  true,
		Enter:     &ui.Motion{Y: 16, Opacity: 0, Scale: 0.98},
		Exit:      &ui.Motion{Opacity: 0, Scale: 0.98},
	}
}

// iconButton renders a 28x28 or 32x32 frameless vector icon button with smooth
// color transitions. Setting Label preserves accessibility and deterministic clicking.
func iconButton(c *ui.Context, icon *ui.SVG, label string, active bool, pal palette) ui.Element {
	btn := ui.ButtonBase(c).
		Size(30, 30).
		Radius(7).
		Center().
		Transition(colorEase).
		Label(label)
	fg := pal.textMuted
	if active {
		btn.Background(pal.accentSoft).Border(1, pal.accentGlow)
		fg = pal.accent
	} else if btn.Hovered() {
		btn.Background(pal.rowHover)
		fg = pal.text
	}
	btn.TextColor(fg).Children(func() {
		ui.Icon(c, icon).Size(15, 15)
	})
	return btn
}

// ghostActionButton renders a lightweight icon+text action without heavy borders.
func ghostActionButton(c *ui.Context, icon *ui.SVG, label string, pal palette) ui.Element {
	btn := ui.ButtonBase(c).
		Height(24).
		Padding(0, 8).
		Gap(5).
		Radius(6).
		AlignItems(ui.Center).
		Transition(colorEase).
		Label(label)
	fg := pal.textBody
	if btn.Hovered() {
		btn.Background(pal.rowHover)
		fg = pal.text
	}
	btn.TextColor(fg).Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13)
		}
		ui.Text(c, label).FontSize(12).SingleLine()
	})
	return btn
}

// statusPill renders the clickable four-state index anchor in the footer bar
// with a colored status dot (breathing softly while scanning) and smooth color
// transitions between states.
func statusPill(c *ui.Context, dotColor ui.Color, pulsing bool, label string, bg, fg ui.Color, pal palette) ui.Element {
	btn := ui.ButtonBase(c).
		Height(24).
		Padding(0, 10).
		Gap(6).
		Radius(12).
		AlignItems(ui.Center).
		Background(bg).
		TextColor(fg).
		Transition(colorEase).
		Label(label)
	if btn.Hovered() {
		btn.Border(1, pal.panelEdge)
	}
	btn.Children(func() {
		dot := ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Transition(ui.ElementTransition{Colors: true, Duration: 220 * time.Millisecond})
		if pulsing {
			p := dot.Loop("dot-pulse", 1300*time.Millisecond, ui.Bounce(ui.EaseInOut))
			dot.Opacity(0.45+0.55*p).Shadow(0, 0, 4+4*p, 0, pal.accentGlow)
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
	})
	return btn
}

// filterChip renders a compact clickable quick-filter pill.
func filterChip(c *ui.Context, icon *ui.SVG, label string, pal palette) ui.Element {
	btn := ui.ButtonBase(c).
		Height(30).
		Padding(0, 12).
		Gap(6).
		Radius(15).
		AlignItems(ui.Center).
		Background(pal.chipBG).
		Border(1, pal.chipBorder).
		TextColor(pal.textBody).
		Transition(colorEase).
		Label(label)
	if btn.Hovered() {
		btn.Background(pal.chipHover).
			Border(1, pal.accent).
			TextColor(pal.accent).
			Shadow(0, 3, 10, 0, pal.accentGlow)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13)
		}
		ui.Text(c, label).FontSize(12).FontWeight(500).SingleLine()
	})
	return btn
}

// filterTile renders a light, borderless-at-rest Bento quick-filter tile with
// a tinted icon badge, bold label, subtle DSL caption, and hover lift + border.
func filterTile(c *ui.Context, icon *ui.SVG, iconFG, iconBG ui.Color, label, caption string, pal palette) ui.Element {
	btn := ui.ButtonBase(c).
		Grow(1).
		Height(54).
		Padding(8, 10).
		Gap(10).
		Radius(10).
		AlignItems(ui.Center).
		Justify(ui.Start).
		Background(pal.rowAlt).
		Border(1, ui.Transparent).
		Transition(colorEase).
		Label(label)
	if btn.Hovered() {
		btn.Background(pal.panel).
			Border(1, iconFG).
			Shadow(0, 4, 14, 0, pal.cardShadow)
	}
	btn.Children(func() {
		ui.Box(c).Size(30, 30).Radius(8).Center().Background(iconBG).Children(func() {
			ui.Icon(c, icon).Size(15, 15).TextColor(iconFG)
		})
		ui.Column(c).Gap(1).Children(func() {
			ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
			ui.Text(c, caption).FontSize(10.5).TextColor(pal.textMuted).SingleLine()
		})
	})
	return btn
}

// syntaxChip renders a quiet, frameless-feel complementary query syntax hint
// below the Bento board; clicking populates the search bar with that syntax.
func syntaxChip(c *ui.Context, token, desc string, pal palette) ui.Element {
	btn := ui.ButtonBase(c).
		Height(24).
		Padding(0, 8).
		Gap(5).
		Radius(6).
		AlignItems(ui.Center).
		Border(1, ui.Transparent).
		Transition(colorEase).
		Label(token)
	if btn.Hovered() {
		btn.Background(pal.panel).Border(1, pal.panelEdge)
	}
	btn.Children(func() {
		ui.Text(c, token).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
		ui.Text(c, desc).FontSize(11).TextColor(pal.textMuted).SingleLine()
	})
	return btn
}

// volumeChip renders a status badge for one volume; the active volume pulses
// gently while scanning.
func volumeChip(c *ui.Context, dotColor ui.Color, text string, active bool, pal palette) {
	bg := pal.chipBG
	fg := pal.textMuted
	border := pal.chipBorder
	if active {
		bg = pal.accentSoft
		fg = pal.accent
		border = pal.accent
	}
	ui.Row(c).
		Height(24).
		Padding(0, 9).
		Gap(5).
		Radius(12).
		AlignItems(ui.Center).
		Background(bg).
		Border(1, border).
		Transition(colorEase).
		Children(func() {
			dot := ui.Box(c).Size(6, 6).Radius(3).Background(dotColor)
			if active {
				p := dot.Loop("vol-pulse", 1200*time.Millisecond, ui.Bounce(ui.EaseInOut))
				dot.Opacity(0.4 + 0.6*p)
			}
			ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
		})
}

// sortColumnHeader renders a clickable table header column with sort indicator
// and smooth hover transition.
func sortColumnHeader(c *ui.Context, label string, active, desc bool, width float32, pal palette) ui.Element {
	display := label
	if active {
		if desc {
			display += " ↓"
		} else {
			display += " ↑"
		}
	}
	btn := ui.ButtonBase(c).
		Width(width).
		Height(24).
		Padding(0, 4).
		Radius(5).
		AlignItems(ui.Center).
		Justify(ui.Start).
		Transition(colorEase).
		Label(label)
	fg := pal.textMuted
	weight := 500
	if active {
		fg = pal.accent
		weight = 600
	} else if btn.Hovered() {
		btn.Background(pal.rowHover)
		fg = pal.text
	}
	btn.TextColor(fg).Children(func() {
		ui.Text(c, display).FontSize(12).FontWeight(weight).SingleLine()
	})
	return btn
}

// kbdCap renders a tactile bordered keyboard shortcut keycap (e.g. Enter, Tab).
func kbdCap(c *ui.Context, keyText string, pal palette) {
	ui.Box(c).
		Height(18).
		Padding(0, 5).
		Radius(4).
		Center().
		Background(pal.kbdBG).
		Border(1, pal.kbdBorder).
		Children(func() {
			ui.Text(c, keyText).FontSize(10).FontWeight(600).TextColor(pal.textMuted).SingleLine()
		})
}

// scanProgressFraction computes a smooth, monotonic forward-advancing visual
// fill ratio in [0.08, 0.95] from real volume position and indexed node count.
// It never displays a numeric percentage and never moves backward as indexing
// progresses.
func scanProgressFraction(snap SearchSnapshot) float32 {
	const (
		minFill = 0.08
		maxFill = 0.95
	)
	nodeCrawl := 0.88 * (1 - math.Exp(-float64(snap.IndexedNodes)/350000.0))
	var frac float64
	if n := len(snap.Volumes); n > 0 {
		pos := indexVolumePosition(snap)
		if pos <= 0 {
			pos = 1
		}
		if pos > n {
			pos = n
		}
		completed := float64(pos-1) / float64(n)
		slice := 1.0 / float64(n)
		frac = completed + slice*nodeCrawl
	} else {
		frac = nodeCrawl
	}
	if frac < minFill {
		frac = minFill
	}
	if frac > maxFill {
		frac = maxFill
	}
	return float32(frac)
}

type snowFlakeSpec struct {
	key    string
	period time.Duration
	phase  float64
	size   float32
	driftX float64
	swayX  float64
	dropY  float64
	spin   float32
	isIcon bool
}

var scanSnowFlakes = []snowFlakeSpec{
	{key: "sf1", period: 1600 * time.Millisecond, phase: 0.00, size: 9, driftX: -22, swayX: 4.5, dropY: 13, spin: 120, isIcon: true},
	{key: "sf2", period: 2000 * time.Millisecond, phase: 0.22, size: 7, driftX: -36, swayX: -5.0, dropY: 15, spin: -150, isIcon: true},
	{key: "sf3", period: 1450 * time.Millisecond, phase: 0.45, size: 8, driftX: -14, swayX: 3.5, dropY: 12, spin: 90, isIcon: true},
	{key: "sf4", period: 2200 * time.Millisecond, phase: 0.68, size: 6, driftX: -44, swayX: -4.0, dropY: 14, spin: -110, isIcon: true},
	{key: "sf5", period: 1300 * time.Millisecond, phase: 0.15, size: 3.5, driftX: -28, swayX: 5.5, dropY: 11, spin: 0, isIcon: false},
	{key: "sf6", period: 1750 * time.Millisecond, phase: 0.58, size: 3.0, driftX: -18, swayX: -3.5, dropY: 13, spin: 0, isIcon: false},
}

// scanningSweepBar renders a unidirectional forward-advancing progress bar
// with a left-to-right luminous shimmer wave, a refined ice-blue leading glow,
// and delicate snowflakes fluttering gently off the advancing head.
func scanningSweepBar(c *ui.Context, snap SearchSnapshot, pal palette) {
	// 24px stage gives drifting snowflakes breathing room below the 6px track.
	stage := ui.Box(c).FillWidth().Height(24).Padding(5, 0, 13, 0)
	pct := stage.AnimateTo("scan-fill", scanProgressFraction(snap)*100, ui.Smooth)
	stage.Children(func() {
		track := ui.Box(c).
			FillWidth().
			Height(6).
			Radius(3).
			Background(pal.chipBG)
		track.Children(func() {
			fill := ui.Box(c).
				WidthPercent(pct).
				FillHeight().
				Radius(3).
				LinearGradient(ui.LinearGradient{
					Angle: 90,
					Stops: []ui.GradientStop{
						{At: 0, Color: pal.accent},
						{At: 0.75, Color: pal.shimmerHi},
						{At: 1, Color: pal.shimmerHi},
					},
				})
			wave := fill.Loop("scan-wave", 1500*time.Millisecond, ui.EaseOut)
			pulse := fill.Loop("head-pulse", 1100*time.Millisecond, ui.Bounce(ui.EaseInOut))
			fill.Children(func() {
				// Unidirectional left-to-right luminous shimmer inside the clipped fill.
				ui.Box(c).Fill().Radius(3).Clip().Children(func() {
					ui.Box(c).
						WidthPercent(36).
						FillHeight().
						Opacity(0.50*(1-0.35*wave)).
						LinearGradient(ui.LinearGradient{
							Angle: 90,
							Stops: []ui.GradientStop{
								{At: 0, Color: ui.Transparent},
								{At: 0.5, Color: pal.onAccent},
								{At: 1, Color: ui.Transparent},
							},
						}).
						TranslatePercent(-100+360*wave, 0)
				})

				// Soft ice-blue leading tip with subtle breathing aura.
				ui.Box(c).
					Absolute().
					Right(-2).
					Top(-1).
					Size(8, 8).
					Radius(4).
					Background(pal.shimmerHi).
					Opacity(0.70+0.30*pulse).
					Shadow(0, 0, 7+5*pulse, 1, pal.accentGlow).
					Center().
					Children(func() {
						ui.Box(c).Size(4, 4).Radius(2).Background(pal.onAccent).Opacity(0.85)
					})

				// Delicate snowflakes & micro-crystals drifting downward from the advancing head.
				for _, sf := range scanSnowFlakes {
					raw := fill.Loop(sf.key, sf.period, ui.Linear)
					p := math.Mod(float64(raw)+sf.phase, 1.0)
					alpha := float32(math.Sin(math.Pi * p))
					dx := float32(sf.driftX*p + sf.swayX*math.Sin(2*math.Pi*p))
					dy := float32(-3.0 + sf.dropY*p)

					flake := ui.Box(c).
						Absolute().
						Right(-2).
						Top(0).
						Size(sf.size, sf.size).
						Center().
						Opacity(alpha*0.85).
						Translate(dx, dy)
					if sf.isIcon {
						flake.Rotate(sf.spin * float32(p)).Children(func() {
							ui.Icon(c, svgSnowflake).Size(sf.size, sf.size).TextColor(pal.accent)
						})
					} else {
						flake.Radius(sf.size / 2).Background(pal.shimmerHi)
					}
				}
			})
		})
	})
}
