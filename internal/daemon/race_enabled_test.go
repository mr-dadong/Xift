//go:build race

package daemon

// raceEnabled mirrors internal/ipc and internal/storage: wall-clock budgets are
// measured under the race detector's instrumentation, which multiplies latency
// by several times, so latency assertions relax or skip when it is on.
const raceEnabled = true
