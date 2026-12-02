//go:build race

package windows

// raceEnabled mirrors internal/provider: the race detector multiplies wall-clock
// latency, so timing tolerances relax when it is on.
const raceEnabled = true
