//go:build !race

package windows

// raceEnabled mirrors internal/provider: without the race detector's
// instrumentation the full timing tolerances apply.
const raceEnabled = false
