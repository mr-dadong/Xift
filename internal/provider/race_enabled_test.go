//go:build race

package provider

// raceEnabled mirrors internal/daemon, internal/ipc and internal/storage: the
// race detector instruments every memory access, which multiplies wall-clock
// latency, so latency assertions relax or skip when it is on.
const raceEnabled = true
