//go:build windows

package windows

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

// memVolume is an in-memory volumeReader over a synthetic volume image:
// boot sector at offset 0 and the $MFT clusters at the LCN $MFT record 0 names.
type memVolume struct {
	image    []byte
	mu       sync.Mutex
	reads    int
	failAt   int64 // fail once a read overlaps this offset (0 = never)
	failErr  error
	delay    time.Duration
	readHook func(off int64)
}

func (v *memVolume) ReadAt(ctx context.Context, off int64, p []byte) (int, error) {
	if v.readHook != nil {
		v.readHook(off)
	}
	if v.delay > 0 {
		select {
		case <-time.After(v.delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	v.mu.Lock()
	v.reads++
	v.mu.Unlock()
	if v.failAt > 0 && off <= v.failAt && v.failAt < off+int64(len(p)) {
		if v.failErr == nil {
			v.failErr = errors.New("injected I/O failure")
		}
		return 0, v.failErr
	}
	if off >= int64(len(v.image)) {
		return 0, nil
	}
	n := copy(p, v.image[off:])
	return n, nil
}

// buildVolumeImage lays a synthetic $MFT stream onto a minimal volume: boot
// sector + $MFT clusters, with record 0 describing the whole stream.
func buildVolumeImage(t *testing.T, records [][]byte) (*memVolume, int64) {
	t.Helper()
	stream, _ := mftTestImage(t, records) // pure $MFT stream with real record 0
	const mftLCN = 4
	mftOff := int64(mftLCN) * testClusterSize
	img := make([]byte, mftOff+int64(len(stream)))
	copy(img, buildTestBootSector(mftLCN))
	copy(img[mftOff:], stream)
	return &memVolume{image: img}, mftOff
}

func sampleRecords(total int) [][]byte {
	root := uint64(5<<48) | 5
	records := make([][]byte, total+1)
	for i := uint64(5); i <= uint64(total); i++ {
		switch {
		case i == 5:
			records[i] = buildTestRecord(testRecord{
				index: i, sequence: 5, inUse: true,
				attrs: []testAttr{
					{typ: attrStandardInformation, resBody: stdInfoBody(0, fileAttrDirectory)},
					{typ: attrFileName, resBody: fileNameBody(root, ".", nameNamespaceWin32, 0, fileAttrDirectory)},
				},
			})
		case i%10 == 0:
			records[i] = buildTestRecord(testRecord{
				index: i, sequence: 1, inUse: true,
				attrs: []testAttr{
					{typ: attrStandardInformation, resBody: stdInfoBody(int64(i), fileAttrDirectory)},
					{typ: attrFileName, resBody: fileNameBody(root, "d"+itoa(i), nameNamespaceWin32, int64(i), fileAttrDirectory)},
				},
			})
		default:
			records[i] = buildTestRecord(testRecord{
				index: i, sequence: 1, inUse: true,
				attrs: []testAttr{
					{typ: attrStandardInformation, resBody: stdInfoBody(int64(i), 0)},
					{typ: attrFileName, resBody: fileNameBody(root, "f"+itoa(i), nameNamespaceWin32, int64(i), 0)},
					{typ: attrData, nonRes: true, realSize: int64(i), runs: encodeTestRunlist([]testExtent{{LCN: 1000 + int64(i), Clusters: 1}})},
				},
			})
		}
	}
	return records
}

func TestRawMFTPipeline(t *testing.T) {
	t.Run("streams records through the ring", func(t *testing.T) {
		vol, _ := buildVolumeImage(t, sampleRecords(200))
		stream, err := openMFTStream(context.Background(), vol)
		if err != nil {
			t.Fatalf("openMFTStream: %v", err)
		}
		var got, last uint64
		ordered := true
		err = stream.ReadRecords(context.Background(), 0, func(index uint64, rec []byte) error {
			if index != 0 && index != last+1 {
				ordered = false
			}
			last = index
			got++
			return nil
		})
		if err != nil {
			t.Fatalf("ReadRecords: %v", err)
		}
		if !ordered {
			t.Fatal("records were not delivered in index order")
		}
		// Records 0..200: the caller's slice plus the synthetic record 0.
		if got != 201 {
			t.Fatalf("got %d records, want 201", got)
		}
	})

	t.Run("context cancellation stops both goroutines", func(t *testing.T) {
		vol, _ := buildVolumeImage(t, sampleRecords(400))
		vol.delay = time.Millisecond
		stream, err := openMFTStream(context.Background(), vol)
		if err != nil {
			t.Fatalf("openMFTStream: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		before := runtime.NumGoroutine()
		done := make(chan error, 1)
		go func() {
			done <- stream.ReadRecords(ctx, 0, func(index uint64, rec []byte) error {
				if index >= 40 {
					cancel()
				}
				return nil
			})
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("ReadRecords did not return after cancellation")
		}
		// Give the reader goroutine a moment to unwind, then confirm no leak.
		deadline := time.Now().Add(2 * time.Second)
		for runtime.NumGoroutine() > before+1 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if n := runtime.NumGoroutine(); n > before+1 {
			t.Fatalf("goroutines: before=%d after=%d (leak)", before, n)
		}
	})

	t.Run("prompt cancellation on a slow reader", func(t *testing.T) {
		vol, _ := buildVolumeImage(t, sampleRecords(200))
		vol.delay = 50 * time.Millisecond
		stream, err := openMFTStream(context.Background(), vol)
		if err != nil {
			t.Fatalf("openMFTStream: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		start := time.Now()
		err = stream.ReadRecords(ctx, 0, func(uint64, []byte) error { return nil })
		if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected error: %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("cancellation took %v", elapsed)
		}
	})
}

// TestRawMFTPipelineFallbackBeforeWrite verifies the invariant the fallback chain
// relies on: when reading fails, no record reaches the writer, so a fallback can
// start over without a half-written volume.
func TestRawMFTPipelineFallbackBeforeWrite(t *testing.T) {
	records := sampleRecords(200)
	vol, mftOff := buildVolumeImage(t, records)
	// Fail in the middle of the $MFT stream.
	vol.failAt = mftOff + int64(len(records))*testRecordSize/2

	p := New(nil, provider.Options{DisableLowPriority: true})
	w := &collectWriter{}
	_, err := p.scanVolumeRawMFT(context.Background(), vol, rawMFTScanOptions{
		VolID: 1, RootFRN: uint64(5<<48) | 5, RootName: "C:",
		Rules: filter.DefaultRuleEngine(), Writer: w,
	})
	if err == nil {
		t.Fatal("scan succeeded despite an injected I/O failure")
	}
	var ioErr errRawMFTIO
	if !errors.As(err, &ioErr) {
		t.Fatalf("error = %v, want errRawMFTIO", err)
	}
	if len(w.recs) != 0 {
		t.Fatalf("%d records written before the failure; fallback would inherit a half-written volume", len(w.recs))
	}
}

func TestRawMFTOpenRejectsBrokenStructure(t *testing.T) {
	base := sampleRecords(20)
	cases := []struct {
		name  string
		mut   func(*memVolume)
		check func(error) bool
	}{
		{
			name: "not NTFS",
			mut: func(v *memVolume) {
				copy(v.image[3:], []byte("FAT32   "))
			},
			check: func(err error) bool { var e errRawMFTInvalid; return errors.As(err, &e) },
		},
		{
			name: "record 0 corrupt",
			mut: func(v *memVolume) {
				// Corrupt the update-sequence value of record 0.
				off := 4 * testClusterSize
				v.image[off+0x30] ^= 0xFF
			},
			check: func(err error) bool { var e errRawMFTInvalid; return errors.As(err, &e) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vol, _ := buildVolumeImage(t, base)
			tc.mut(vol)
			_, err := openMFTStream(context.Background(), vol)
			if err == nil {
				t.Fatal("openMFTStream accepted a broken volume")
			}
			if !tc.check(err) {
				t.Fatalf("error = %v, want errRawMFTInvalid", err)
			}
		})
	}
}
