//go:build !race

package provider

// raceEnabled mirrors internal/daemon, internal/ipc and internal/storage: without
// the race detector's instrumentation the full latency assertions apply.
const raceEnabled = false
