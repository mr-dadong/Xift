package filter

import "testing"

// TestPrunedDirSetReplaceVolumePrealloc checks the batch-install optimisation:
// installing a large volume set into a live table must not rehash repeatedly.
func TestPrunedDirSetReplaceVolumePrealloc(t *testing.T) {
	const n = 300_000
	src := NewPrunedDirSet(n)
	for i := 0; i < n; i++ {
		src.Set(1, uint64(i)+1, DirFlagPrunedDescendant)
	}

	live := NewPrunedDirSet(64)
	live.Set(2, 1, DirFlagSystem) // other-volume entry must survive
	live.Set(2, 2, DirFlagHardExcluded)

	before := len(live.slots)
	live.ReplaceVolume(1, src)
	after := len(live.slots)

	if live.Len() != n+2 {
		t.Fatalf("len = %d, want %d", live.Len(), n+2)
	}
	if !live.IsSystem(2, 1) || !live.IsPruned(2, 2) {
		t.Fatal("other-volume entries were disturbed")
	}
	if got := live.MemoryBytes(); got <= 0 {
		t.Fatal("no memory accounted")
	}
	// The load factor guarantees room for n+2 under 78%; a single reservation
	// means the final table is at most twice the minimum required size.
	minSlots := (n + 2) * prunedLoadDen / prunedLoadNum
	if after > nextPow2(minSlots)*2 {
		t.Fatalf("table grew to %d slots from %d (min %d): repeated rehash", after, before, minSlots)
	}
}

// BenchmarkReplaceVolume measures a large batch install into a live set.
func BenchmarkReplaceVolume(b *testing.B) {
	const n = 300_000
	src := NewPrunedDirSet(n)
	for i := 0; i < n; i++ {
		src.Set(1, uint64(i)+1, DirFlagPrunedDescendant)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		live := NewPrunedDirSet(64)
		live.Set(2, 1, DirFlagSystem)
		b.StartTimer()
		live.ReplaceVolume(1, src)
	}
}
