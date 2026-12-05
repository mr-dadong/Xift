package daemon

import "testing"

// TestScanLooksComplete guards the rule that a compensating scan may only delete
// rows it could not see when it saw most of what the index already held.
//
// The measured failure this prevents: an elevated MFT rebuild indexed 5,010,812
// keys, the unprivileged daemon's compensation reached 1,063,382 of them, and
// tombstoning the difference silently discarded 4.4M rows.
func TestScanLooksComplete(t *testing.T) {
	cases := []struct {
		name   string
		before int
		seen   int
		want   bool
	}{
		{"privileged build validated by unprivileged walk", 5010812, 1063382, false},
		{"ordinary drift", 1000000, 995000, true},
		{"every row seen", 500, 500, true},
		{"empty index", 0, 1200, true},
		{"small directory removed", 20000, 19000, true},
		{"deletion under 40 percent is honoured", 20000, 13000, true},
		{"deletion over 40 percent is refused", 20000, 8000, false},
		{"a collapse beyond a quarter is refused", 4000000, 1000000, false},
	}
	for _, c := range cases {
		if got := scanLooksComplete(c.before, c.seen); got != c.want {
			t.Errorf("%s: scanLooksComplete(%d, %d) = %v, want %v",
				c.name, c.before, c.seen, got, c.want)
		}
	}
}
