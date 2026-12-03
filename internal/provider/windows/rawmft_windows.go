//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

const (
	// mftChunkSize is the streaming read size. Measured on the reference machine
	// at 1/4/16 MiB (C: 2782/1971/1685 ms), 16 MiB wins and keeps the I/O large
	// enough to stay sequential.
	mftChunkSize = 16 << 20
	// mftChunkRing is how many chunk buffers rotate between the reader and the
	// parser. Three is the minimum that lets the reader stay one chunk ahead
	// while the parser holds one and the returned one is refilled.
	mftChunkRing = 3
)

// volumeReader is the read-only device surface the raw scan needs. Tests inject
// an in-memory implementation; production wraps a GENERIC_READ volume handle.
type volumeReader interface {
	// ReadAt fills p from volume offset off, returning a short read at EOF.
	ReadAt(ctx context.Context, off int64, p []byte) (int, error)
}

// mftStreamReader reads $MFT through volumeReader following the record-0 data
// runlist, decoding FILE records in a parser goroutine while a second goroutine
// keeps the next chunk in flight.
type mftStreamReader struct {
	vr       volumeReader
	geom     ntfsGeometry
	runBytes []int64 // byte offset and length of each $MFT data run
	mftSize  int64   // logical $MFT stream size in bytes
}

var errMFTNoDataRun = errors.New("mft: record 0 has no data runlist")

// openMFTStream validates the $MFT structure and returns a record reader over
// the volume. Any structural problem is reported as errRawMFTInvalid so the
// caller can fall back to the journal or directory path.
func openMFTStream(ctx context.Context, vr volumeReader) (*mftStreamReader, error) {
	boot := make([]byte, 512)
	n, err := vr.ReadAt(ctx, 0, boot)
	if err != nil {
		return nil, errRawMFTIO{err: err}
	}
	if n < 512 {
		return nil, errRawMFTInvalid{reason: "short boot sector read"}
	}
	geom, err := parseNTFSBoot(boot)
	if err != nil {
		return nil, errRawMFTInvalid{reason: err.Error()}
	}

	// Record 0 sits at a cluster boundary after the boot sector region.
	recSize := geom.RecordSize
	first := make([]byte, recSize+geom.ClusterSize)
	base := geom.MFTStartLCN * int64(geom.ClusterSize)
	n, err = vr.ReadAt(ctx, base, first)
	if err != nil {
		return nil, errRawMFTIO{err: err}
	}
	if n < recSize {
		return nil, errRawMFTInvalid{reason: "short $MFT record 0 read"}
	}
	r0, ok := newMFTRunParser(geom).parse(first[:recSize])
	if !ok {
		return nil, errRawMFTInvalid{reason: "record 0 failed validation"}
	}
	if len(r0.DataExtents) == 0 {
		return nil, errRawMFTInvalid{reason: errMFTNoDataRun.Error()}
	}
	if !r0.HasSize || r0.Size <= 0 {
		return nil, errRawMFTInvalid{reason: "record 0 has no $MFT size"}
	}

	runs := make([]int64, 0, len(r0.DataExtents)*2)
	var streamStart int64
	for _, e := range r0.DataExtents {
		if e.LCN < 0 {
			// Sparse holes carry no records; skip their logical extent.
			streamStart += e.Clusters * int64(geom.ClusterSize)
			continue
		}
		runs = append(runs, e.LCN*int64(geom.ClusterSize), streamStart, e.Clusters*int64(geom.ClusterSize))
		streamStart += e.Clusters * int64(geom.ClusterSize)
	}
	if len(runs) == 0 {
		return nil, errRawMFTInvalid{reason: errMFTNoDataRun.Error()}
	}
	return &mftStreamReader{vr: vr, geom: geom, runBytes: runs, mftSize: r0.Size}, nil
}

// chunkJob is one in-flight read: a byte range of the $MFT stream and the
// reusable buffer it fills.
type chunkJob struct {
	buf    []byte
	offset int64 // logical $MFT stream offset of buf[0]
	want   int64
}

// ReadRecords streams FILE records from startRecord, feeding each to fn from a
// single parser goroutine while a reader goroutine keeps reads overlapped.
// Context cancellation stops both goroutines before returning.
func (s *mftStreamReader) ReadRecords(ctx context.Context, startRecord uint64, fn func(index uint64, rec []byte) error) error {
	recSize := int64(s.geom.RecordSize)
	startByte := int64(startRecord) * recSize
	if startByte >= s.mftSize {
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Buffers are preallocated in Go heap memory and rotate; the reader never
	// allocates per chunk.
	free := make(chan *chunkJob, mftChunkRing)
	jobs := make(chan *chunkJob, 1)
	for i := 0; i < mftChunkRing; i++ {
		free <- &chunkJob{buf: make([]byte, mftChunkSize)}
	}

	var (
		readErr    error
		readerDone = make(chan struct{})
	)
	go func() {
		defer close(readerDone)
		defer close(jobs)
		runtime.LockOSThread() // stay on one OS thread across blocking reads
		defer runtime.UnlockOSThread()

		off := startByte
		for off < s.mftSize {
			if err := ctx.Err(); err != nil {
				readErr = err
				return
			}
			var job *chunkJob
			select {
			case job = <-free:
			case <-ctx.Done():
				readErr = ctx.Err()
				return
			}
			want := int64(mftChunkSize)
			if want > s.mftSize-off {
				want = s.mftSize - off
			}
			n, err := s.readStreamAt(ctx, off, job.buf[:want])
			if err != nil && !errors.Is(err, errShortMFTRead) {
				readErr = err
				free <- job
				return
			}
			if n == 0 {
				free <- job
				return
			}
			job.offset, job.want = off, int64(n)
			off += int64(n)
			select {
			case jobs <- job:
			case <-ctx.Done():
				readErr = ctx.Err()
				free <- job
				return
			}
		}
	}()

	var parseErr error
	for job := range jobs {
		buf := job.buf[:job.want]
		// Records never straddle a chunk: the chunk size is a multiple of the
		// record size and the stream is truncated at record boundaries.
		for o := int64(0); o+recSize <= job.want; o += recSize {
			idx := uint64((job.offset + o) / recSize)
			if err := fn(idx, buf[o:o+recSize]); err != nil {
				parseErr = err
				cancel()
				break
			}
		}
		free <- job
		if parseErr != nil {
			// Drain remaining jobs so the reader can exit.
			for range jobs {
			}
			break
		}
	}
	<-readerDone
	if parseErr != nil {
		return parseErr // a writer/consumer error: the caller must not fall back
	}
	if readErr != nil {
		if errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) {
			return readErr
		}
		return errRawMFTIO{err: readErr}
	}
	return nil
}

var errShortMFTRead = errors.New("mft: short read")

// readStreamAt maps a logical $MFT offset onto the volume's data runs and reads
// across run boundaries into p.
func (s *mftStreamReader) readStreamAt(ctx context.Context, off int64, p []byte) (int, error) {
	filled := 0
	for filled < len(p) {
		logical := off + int64(filled)
		phys, ok := s.mapLogical(logical)
		if !ok {
			return filled, errShortMFTRead
		}
		// Clip to the end of this run.
		runEndLogical := s.runEnd(logical)
		limit := int64(len(p) - filled)
		if runEndLogical-logical < limit {
			limit = runEndLogical - logical
		}
		n, err := s.vr.ReadAt(ctx, phys, p[filled:filled+int(limit)])
		filled += n
		if err != nil {
			if n > 0 {
				continue
			}
			return filled, err
		}
		if n == 0 {
			return filled, errShortMFTRead
		}
	}
	return filled, nil
}

// mapLogical maps a logical $MFT stream offset to a physical volume offset.
func (s *mftStreamReader) mapLogical(logical int64) (int64, bool) {
	for i := 0; i < len(s.runBytes); i += 3 {
		physBase, logicalBase, length := s.runBytes[i], s.runBytes[i+1], s.runBytes[i+2]
		if logical >= logicalBase && logical < logicalBase+length {
			return physBase + (logical - logicalBase), true
		}
	}
	return 0, false
}

// runEnd returns the logical end of the run containing logical.
func (s *mftStreamReader) runEnd(logical int64) int64 {
	for i := 0; i < len(s.runBytes); i += 3 {
		logicalBase, length := s.runBytes[i+1], s.runBytes[i+2]
		if logical >= logicalBase && logical < logicalBase+length {
			return logicalBase + length
		}
	}
	return logical
}

// handleReader adapts a read-only volume handle to volumeReader.
type handleReader struct{ h windows.Handle }

func (r handleReader) ReadAt(ctx context.Context, off int64, p []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	_, err := windows.Seek(r.h, off, 0)
	if err != nil {
		return 0, err
	}
	var n uint32
	err = windows.ReadFile(r.h, p, &n, nil)
	if err != nil {
		return int(n), err
	}
	return int(n), nil
}

// rawMFTScanOptions is the platform layer's view of one raw scan request.
type rawMFTScanOptions struct {
	VolID    uint16
	RootFRN  uint64
	RootName string
	Rules    *filter.RuleEngine
	Writer   provider.SegmentWriter
	Loader   filter.SkeletonIgnoreLoader
	Budget   int64
}

// mftWriteCounter records how many records reached the real writer, so a
// failure after the first write can never trigger a retry that duplicates nodes.
type mftWriteCounter struct {
	w   provider.SegmentWriter
	n   int
	err error
}

func (c *mftWriteCounter) WriteRecord(rec provider.ScanRecord) error {
	if c.err != nil {
		return c.err
	}
	if err := c.w.WriteRecord(rec); err != nil {
		c.err = err
		return err
	}
	c.n++
	return nil
}

// errRawMFTMidWrite marks a raw-scan failure that happened after some records
// were already written. Such a failure must surface as-is: retrying the volume
// on another path would write those nodes twice.
type errRawMFTMidWrite struct {
	cause  error
	wroteN int
}

func (e errRawMFTMidWrite) Error() string {
	return fmt.Sprintf("raw mft failed after %d records were written: %v", e.wroteN, e.cause)
}
func (e errRawMFTMidWrite) Unwrap() error { return e.cause }

// scanVolumeRawMFT runs the single-pass raw scan against a volume handle and
// installs the resulting PrunedDirSet into the live pruner. Any failure that
// follows a write is wrapped so the caller cannot fall back on a half-written
// volume.
func (p *Provider) scanVolumeRawMFT(ctx context.Context, hr volumeReader, opts rawMFTScanOptions) (rawMFTStats, error) {
	stream, err := openMFTStream(ctx, hr)
	if err != nil {
		return rawMFTStats{}, err
	}
	cw := &mftWriteCounter{w: opts.Writer}
	stats, err := scanRawMFT(ctx, stream, stream.geom, rawMFTConfig{
		VolID:        opts.VolID,
		RootFRN:      opts.RootFRN,
		RootName:     opts.RootName,
		Rules:        opts.Rules,
		Writer:       cw,
		IgnoreLoader: opts.Loader,
		Budget:       opts.Budget,
	})
	if err != nil {
		if cw.n > 0 {
			return stats, errRawMFTMidWrite{cause: err, wroteN: cw.n}
		}
		return stats, err
	}
	if stats.Pruned != nil {
		p.pruner.InstallVolumeSet(opts.VolID, stats.Pruned)
	}
	return stats, nil
}

// scanOutcome records the path a volume's last full scan actually took. It is
// read back through ScanOutcome and published in status.
type scanOutcome struct {
	mode   provider.ScanMode
	reason string
}

// recordOutcome stores the last scan outcome for volID.
func (p *Provider) recordOutcome(volID uint16, mode provider.ScanMode, reason string) {
	p.outcomeMu.Lock()
	if p.outcomes == nil {
		p.outcomes = make(map[uint16]scanOutcome, 4)
	}
	p.outcomes[volID] = scanOutcome{mode: mode, reason: reason}
	p.outcomeMu.Unlock()
}

// ScanOutcome implements provider.ScanOutcomeReporter. It reports the mode and
// fallback reason of the volume's last FullScan; the zero values mean no scan
// has run yet.
func (p *Provider) ScanOutcome(vol provider.VolumeInfo) (provider.ScanMode, string) {
	p.outcomeMu.Lock()
	defer p.outcomeMu.Unlock()
	if o, ok := p.outcomes[vol.VolID]; ok {
		return o.mode, o.reason
	}
	return "", ""
}
