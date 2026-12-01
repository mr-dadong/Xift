//go:build !race

package daemon

// raceEnabled mirrors internal/ipc and internal/storage: wall-clock budgets are
// measured without the race detector's instrumentation, so the full latency
// assertions apply.
const raceEnabled = false
