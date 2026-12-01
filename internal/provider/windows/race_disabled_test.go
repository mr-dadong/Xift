//go:build !race

package windows

// raceEnabled mirrors internal/daemon and internal/ipc: wall-clock ratios measured
// under the race detector are dominated by instrumentation, so timing guards widen
// their bound there while staying strict without it.
const raceEnabled = false
