//go:build windows

package windows

import (
	"runtime"
	"testing"
)

// TestDefaultWorkerCount pins the concurrency policy: the default sits at the
// throughput knee rather than scaling with every core, because measured wall
// time is flat from 8 to 16 workers on a 16-core box while scan CPU doubles.
func TestDefaultWorkerCount(t *testing.T) {
	cases := []struct {
		name       string
		gomaxprocs int
		configured int
		want       int
	}{
		{"default on 16 cores", 16, 0, 8},
		{"default on 32 cores caps at 8", 32, 0, 8},
		{"default on 8 cores halves", 8, 0, 4},
		{"default on 6 cores clamps to floor", 6, 0, 4},
		{"default on 4 cores", 4, 0, 4},
		{"default on 2 cores", 2, 0, 2},
		{"default on 1 core", 1, 0, 1},
		{"explicit 24 is honoured", 16, 24, 24},
		{"explicit 1 is honoured", 16, 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveWorkers(c.configured, c.gomaxprocs); got != c.want {
				t.Fatalf("resolveWorkers(configured=%d, gomaxprocs=%d) = %d, want %d",
					c.configured, c.gomaxprocs, got, c.want)
			}
		})
	}
}

// TestDefaultWorkersBelowFullSaturation is the property the user-visible
// stutter rule depends on: on a many-core host the default must leave headroom
// rather than occupying every logical core.
func TestDefaultWorkersBelowFullSaturation(t *testing.T) {
	const cores = 16
	if got := resolveWorkers(0, cores); got >= cores {
		t.Fatalf("default workers = %d on %d cores, want strictly fewer to leave foreground headroom", got, cores)
	}
}

// TestResolveWorkersMatchesGOMAXPROCSOnThisHost guards that the production call
// site (which passes runtime.GOMAXPROCS(0)) actually receives a sane value.
func TestResolveWorkersMatchesGOMAXPROCSOnThisHost(t *testing.T) {
	got := resolveWorkers(0, runtime.GOMAXPROCS(0))
	if got < 1 {
		t.Fatalf("resolveWorkers on this host = %d, want >= 1", got)
	}
	if got > 8 {
		t.Fatalf("resolveWorkers on this host = %d, want <= 8", got)
	}
}
