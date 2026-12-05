package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/mr-dadong/Xift/internal/indexmeta"
	"github.com/mr-dadong/Xift/internal/ipc"
)

const (
	// DefaultPageSize is the default viewport fetch batch size (50-100 rows).
	DefaultPageSize uint16 = 80
	// MaxPageSize is the hard upper bound per FetchViewport RPC.
	MaxPageSize uint16 = 100

	defaultRequestTimeout    = 10 * time.Second
	defaultIndexPollInterval = time.Second
	// defaultDaemonStartGrace is how long background status probes stay quiet
	// after the host lifts the deliberate-absence flag. The host lifts it right
	// when it (re)starts the daemon (fast-build finish, first-run choice), and
	// the endpoint takes a moment to bind; a dial failure in that window is not
	// a genuine disconnect. Once the deadline passes, failures are reported.
	defaultDaemonStartGrace = 5 * time.Second
)

// SearchClient abstracts the IPC client methods used by SearchController.
type SearchClient interface {
	QueryStart(ctx context.Context, text string, sort uint8, desc bool, pathSep byte) (*ipc.QueryResultMeta, error)
	FetchViewport(ctx context.Context, sessionID uint64, offset uint32, limit uint16) (*ipc.ViewportRows, error)
	Cancel(sessionID uint64) error
	Close() error
}

// DialFunc establishes a SearchClient connection to the local Daemon.
type DialFunc func(ctx context.Context) (SearchClient, error)

// NewIPCDialer returns a DialFunc that connects to the local Xift Daemon over
// the authenticated OS IPC transport (Windows Named Pipe + DACL / Unix Domain Socket + peer cred).
func NewIPCDialer(endpoint, clientName string) DialFunc {
	if clientName == "" {
		clientName = "xift-ui"
	}
	return func(ctx context.Context) (SearchClient, error) {
		return ipc.DialWithName(ctx, endpoint, clientName)
	}
}

// SearchConfig configures a SearchController.
type SearchConfig struct {
	Dial              DialFunc
	PageSize          uint16
	PathSep           byte
	RequestTimeout    time.Duration
	IndexPollInterval time.Duration
	// DaemonStartGrace bounds how long dial failures stay quiet after the host
	// lifts the deliberate-absence flag, while the daemon it restarted comes up.
	// Zero uses defaultDaemonStartGrace.
	DaemonStartGrace time.Duration
	Now              func() time.Time
	OnChange         func()
}

// SearchSnapshot is an immutable view of the current search state for the UI thread.
type SearchSnapshot struct {
	QueryText    string
	Sort         uint8
	Desc         bool
	SessionID    uint64
	Total        uint64
	Retained     uint32
	Truncated    bool
	CostMicros   uint32
	Warnings     []string
	PageOffset   uint32
	Rows         []ipc.ViewportRow
	Loading      bool
	Disconnected bool
	Error        string
	// DaemonPending reports that the desktop host has intentionally not started
	// the daemon yet (first-run index choice, one-shot elevated rebuild), so an
	// unreachable endpoint is expected rather than an error.
	DaemonPending bool
	// DaemonStarting reports that the host just lifted DaemonPending and is
	// bringing the daemon up right now: dial failures are expected for a short
	// grace window, and the UI reads as "loading the index" instead of an error.
	DaemonStarting bool
	// Indexing reports that the daemon is building its first index.
	Indexing       bool
	IndexedNodes   uint64
	CommittedNodes uint64
	IndexDone      bool
	IndexError     string
	// CurrentVolume, Volumes, ElapsedMS and Workers mirror the optional
	// index.status fields; older daemons leave them zero-valued.
	CurrentVolume string
	Volumes       []ipc.VolumeScanStatus
	ElapsedMS     int64
	Workers       int
	// IndexCompletedAt is stamped once when this controller observes the
	// scanning -> done transition and stays zero otherwise.
	IndexCompletedAt time.Time
	// LastBuild is the persisted outcome of the last completed build (duration,
	// node count, finish time) and survives process restarts.
	LastBuild    indexmeta.BuildSummary
	HasLastBuild bool
}

// RowAt returns the materialized row for global virtual index idx if it resides
// in the currently loaded page.
func (s SearchSnapshot) RowAt(idx int) (ipc.ViewportRow, bool) {
	if idx < 0 {
		return ipc.ViewportRow{}, false
	}
	u := uint32(idx)
	if u < s.PageOffset {
		return ipc.ViewportRow{}, false
	}
	local := int(u - s.PageOffset)
	if local < 0 || local >= len(s.Rows) {
		return ipc.ViewportRow{}, false
	}
	return s.Rows[local], true
}

// SearchController executes IPC handshake, QueryStart, and FetchViewport in background
// goroutines while isolating UI state by (queryGen, pageSeq) so stale responses can never
// overwrite newer queries or pages.
type SearchController struct {
	dial              DialFunc
	pageSize          uint16
	pathSep           byte
	requestTimeout    time.Duration
	indexPollInterval time.Duration
	nowFn             func() time.Time
	onChange          func()

	mu           sync.Mutex
	client       SearchClient
	closed       bool
	queryText    string
	sort         uint8
	desc         bool
	queryGen     uint64
	pageSeq      uint64
	sessionID    uint64
	total        uint64
	retained     uint32
	truncated    bool
	costMicros   uint32
	warnings     []string
	pageOffset   uint32
	rows         []ipc.ViewportRow
	loading      bool
	disconnected bool
	errMsg       string
	// daemonPending suppresses background connection errors while the host has
	// deliberately left the daemon down; it clears on the first successful reply.
	daemonPending bool
	// daemonStarting suppresses dial failures for a bounded window after the
	// pending flag is lifted: the host restarts the daemon at that moment, so
	// the endpoint may not be bound yet. First success or the deadline ends it.
	daemonStarting   bool
	daemonStartUntil time.Time
	daemonStartGrace time.Duration

	indexing         bool
	indexedNodes     uint64
	committedNodes   uint64
	indexDone        bool
	indexErr         string
	indexWasScanning bool
	indexVolume      string
	indexVolumes     []ipc.VolumeScanStatus
	indexElapsedMS   int64
	indexWorkers     int
	indexCompletedAt time.Time
	lastBuild        indexmeta.BuildSummary
	hasLastBuild     bool
	indexPollCancel  context.CancelFunc
	indexPollGen     uint64

	queryCancel context.CancelFunc
	pageCancel  context.CancelFunc
}

// NewSearchController creates a SearchController with safe defaults.
func NewSearchController(cfg SearchConfig) *SearchController {
	ps := clampPageSize(cfg.PageSize)
	sep := cfg.PathSep
	if sep == 0 {
		sep = byte(os.PathSeparator)
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	pollInterval := cfg.IndexPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultIndexPollInterval
	}
	grace := cfg.DaemonStartGrace
	if grace <= 0 {
		grace = defaultDaemonStartGrace
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &SearchController{
		dial:              cfg.Dial,
		pageSize:          ps,
		pathSep:           sep,
		requestTimeout:    timeout,
		indexPollInterval: pollInterval,
		daemonStartGrace:  grace,
		nowFn:             nowFn,
		onChange:          cfg.OnChange,
	}
}

func clampPageSize(limit uint16) uint16 {
	if limit == 0 {
		return DefaultPageSize
	}
	if limit > MaxPageSize {
		return MaxPageSize
	}
	return limit
}

// SetQuery starts a new background query, superseding any in-flight query or page fetch.
func (s *SearchController) SetQuery(text string, sort uint8, desc bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.queryCancel != nil {
		s.queryCancel()
		s.queryCancel = nil
	}
	if s.pageCancel != nil {
		s.pageCancel()
		s.pageCancel = nil
	}

	s.queryText = text
	s.sort = sort
	s.desc = desc
	s.queryGen++
	gen := s.queryGen
	s.pageSeq++
	pseq := s.pageSeq
	s.sessionID = 0
	s.loading = true
	s.errMsg = ""

	ctx, cancel := context.WithTimeout(context.Background(), s.requestTimeout)
	s.queryCancel = cancel
	s.mu.Unlock()

	s.notify()
	go s.runQuery(ctx, cancel, gen, pseq, text, sort, desc)
}

// Reconnect re-establishes the IPC connection if needed and re-runs the retained query text.
func (s *SearchController) Reconnect() {
	s.mu.Lock()
	text := s.queryText
	sort := s.sort
	desc := s.desc
	s.mu.Unlock()
	s.SetQuery(text, sort, desc)
}

// Disconnect cancels any active query session and closes the IPC connection while preserving
// the current query text, sort, and desc for subsequent Reconnect calls.
func (s *SearchController) Disconnect() {
	s.mu.Lock()
	if s.queryCancel != nil {
		s.queryCancel()
		s.queryCancel = nil
	}
	if s.pageCancel != nil {
		s.pageCancel()
		s.pageCancel = nil
	}
	s.queryGen++
	s.pageSeq++
	s.stopIndexPollingLocked()
	s.indexing = false
	client := s.client
	sid := s.sessionID
	s.client = nil
	s.sessionID = 0
	s.total = 0
	s.retained = 0
	s.truncated = false
	s.costMicros = 0
	s.warnings = nil
	s.pageOffset = 0
	s.rows = nil
	s.loading = false
	s.disconnected = true
	s.mu.Unlock()

	if client != nil {
		if sid != 0 {
			_ = client.Cancel(sid)
		}
		_ = client.Close()
	}
	s.notify()
}

// Close permanently shuts down the SearchController and closes any live IPC connection.
func (s *SearchController) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.queryCancel != nil {
		s.queryCancel()
		s.queryCancel = nil
	}
	if s.pageCancel != nil {
		s.pageCancel()
		s.pageCancel = nil
	}
	s.stopIndexPollingLocked()
	client := s.client
	sid := s.sessionID
	s.client = nil
	s.sessionID = 0
	s.rows = nil
	s.mu.Unlock()

	if client != nil {
		if sid != 0 {
			_ = client.Cancel(sid)
		}
		_ = client.Close()
	}
}

// RequestPage fetches a single viewport page starting at offset with at most MaxPageSize rows.
func (s *SearchController) RequestPage(offset uint32, limit uint16) {
	s.mu.Lock()
	if s.closed || s.sessionID == 0 || s.retained == 0 || s.client == nil {
		s.mu.Unlock()
		return
	}

	reqLimit := clampPageSize(limit)
	if limit == 0 {
		reqLimit = s.pageSize
	}
	if offset >= s.retained {
		s.mu.Unlock()
		return
	}
	remaining := s.retained - offset
	if uint32(reqLimit) > remaining {
		reqLimit = uint16(remaining)
	}

	// Skip redundant fetch if the exact page is already loaded and not loading.
	if !s.loading && s.pageOffset == offset && uint32(len(s.rows)) == uint32(reqLimit) {
		s.mu.Unlock()
		return
	}

	if s.pageCancel != nil {
		s.pageCancel()
		s.pageCancel = nil
	}
	s.pageSeq++
	gen := s.queryGen
	pseq := s.pageSeq
	sid := s.sessionID
	client := s.client
	s.loading = true

	ctx, cancel := context.WithTimeout(context.Background(), s.requestTimeout)
	s.pageCancel = cancel
	s.mu.Unlock()

	go s.runFetchPage(ctx, cancel, client, gen, pseq, sid, offset, reqLimit)
}

func (s *SearchController) ensureClient(ctx context.Context) (SearchClient, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("desktop: search controller closed")
	}
	if s.client != nil {
		c := s.client
		s.mu.Unlock()
		return c, nil
	}
	dial := s.dial
	s.mu.Unlock()

	if dial == nil {
		return nil, errors.New("desktop: no IPC dialer configured")
	}
	c, err := dial(ctx)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = c.Close()
		return nil, errors.New("desktop: search controller closed")
	}
	if s.client != nil {
		existing := s.client
		s.mu.Unlock()
		_ = c.Close()
		return existing, nil
	}
	s.client = c
	s.mu.Unlock()
	return c, nil
}

func (s *SearchController) dropClient(c SearchClient) {
	s.mu.Lock()
	if s.client == c {
		s.client = nil
		s.sessionID = 0
	}
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (s *SearchController) runQuery(ctx context.Context, cancel context.CancelFunc, gen, pseq uint64, text string, sort uint8, desc bool) {
	defer cancel()

	client, err := s.ensureClient(ctx)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		s.commitError(gen, pseq, err, true)
		return
	}

	meta, err := client.QueryStart(ctx, text, sort, desc, s.pathSep)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		isRPC := false
		var rpcErr *ipc.RPCError
		if errors.As(err, &rpcErr) {
			isRPC = true
		}
		if !isRPC {
			s.dropClient(client)
		}
		s.commitError(gen, pseq, err, !isRPC)
		return
	}

	s.mu.Lock()
	if s.closed || gen != s.queryGen {
		s.mu.Unlock()
		return
	}
	s.sessionID = meta.SessionID
	s.total = meta.Total
	s.retained = meta.Retained
	s.truncated = meta.Truncated
	s.costMicros = meta.CostMicros
	s.warnings = append([]string(nil), meta.Warnings...)
	s.disconnected = false
	s.errMsg = ""
	s.markDaemonReachableLocked()
	if meta.Retained == 0 {
		s.pageOffset = 0
		s.rows = nil
		s.loading = false
		s.mu.Unlock()
		s.notify()
		s.refreshIndexStatus(ctx, client, gen)
		return
	}
	fetchLimit := s.pageSize
	if uint32(fetchLimit) > meta.Retained {
		fetchLimit = uint16(meta.Retained)
	}
	s.mu.Unlock()

	s.runFetchPage(ctx, nil, client, gen, pseq, meta.SessionID, 0, fetchLimit)
}

func (s *SearchController) runFetchPage(ctx context.Context, cancel context.CancelFunc, client SearchClient, gen, pseq, sid uint64, offset uint32, limit uint16) {
	if cancel != nil {
		defer cancel()
	}

	vp, err := client.FetchViewport(ctx, sid, offset, limit)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		isRPC := false
		var rpcErr *ipc.RPCError
		if errors.As(err, &rpcErr) {
			isRPC = true
		}
		if !isRPC {
			s.dropClient(client)
		}
		s.commitError(gen, pseq, err, !isRPC)
		return
	}

	s.mu.Lock()
	if s.closed || gen != s.queryGen || pseq != s.pageSeq || vp.SessionID != s.sessionID {
		s.mu.Unlock()
		return
	}
	s.pageOffset = vp.Offset
	s.rows = vp.Rows
	s.loading = false
	s.disconnected = false
	s.errMsg = ""
	s.markDaemonReachableLocked()
	s.mu.Unlock()

	s.notify()
}

func (s *SearchController) commitError(gen, pseq uint64, err error, disconnected bool) {
	s.mu.Lock()
	if s.closed || gen != s.queryGen || pseq != s.pageSeq {
		s.mu.Unlock()
		return
	}
	s.loading = false
	s.disconnected = disconnected
	s.errMsg = err.Error()
	// Never keep stale rows visible as results of a failed/disconnected query.
	s.rows = nil
	s.pageOffset = 0
	if disconnected {
		s.retained = 0
		s.total = 0
		s.truncated = false
		s.sessionID = 0
		s.indexing = false
	}
	s.mu.Unlock()

	s.notify()
	if disconnected {
		s.startIndexPolling()
	}
}

// Snapshot returns a copy of the current search state safe for rendering on the UI thread.
func (s *SearchController) Snapshot() SearchSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	rowsCopy := make([]ipc.ViewportRow, len(s.rows))
	copy(rowsCopy, s.rows)
	warnCopy := make([]string, len(s.warnings))
	copy(warnCopy, s.warnings)
	volCopy := make([]ipc.VolumeScanStatus, len(s.indexVolumes))
	copy(volCopy, s.indexVolumes)

	return SearchSnapshot{
		QueryText:        s.queryText,
		Sort:             s.sort,
		Desc:             s.desc,
		SessionID:        s.sessionID,
		Total:            s.total,
		Retained:         s.retained,
		Truncated:        s.truncated,
		CostMicros:       s.costMicros,
		Warnings:         warnCopy,
		PageOffset:       s.pageOffset,
		Rows:             rowsCopy,
		Loading:          s.loading,
		Disconnected:     s.disconnected,
		Error:            s.errMsg,
		DaemonPending:    s.daemonPending,
		DaemonStarting:   s.daemonStarting,
		Indexing:         s.indexing,
		IndexedNodes:     s.indexedNodes,
		CommittedNodes:   s.committedNodes,
		IndexDone:        s.indexDone,
		IndexError:       s.indexErr,
		CurrentVolume:    s.indexVolume,
		Volumes:          volCopy,
		ElapsedMS:        s.indexElapsedMS,
		Workers:          s.indexWorkers,
		IndexCompletedAt: s.indexCompletedAt,
		LastBuild:        s.lastBuild,
		HasLastBuild:     s.hasLastBuild,
	}
}

func (s *SearchController) notify() {
	if s.onChange != nil {
		s.onChange()
	}
}

// indexAdminClient is the optional admin surface used to read first-scan progress.
type indexAdminClient interface {
	Admin(ctx context.Context, op string, payload []byte) ([]byte, error)
}

// SetDaemonPending records that the desktop host has deliberately left the
// daemon down for now (waiting for the first-run index choice, or running a
// one-shot elevated rebuild). While pending, background status probes treat an
// unreachable endpoint as expected instead of reporting a connection error.
func (s *SearchController) SetDaemonPending(pending bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	changed := s.daemonPending != pending
	s.daemonPending = pending
	if pending {
		// The pending state owns the messaging; drop any stale error so the
		// first-run dialog never sits under a red banner.
		s.disconnected = false
		s.errMsg = ""
		s.daemonStarting = false
		s.daemonStartUntil = time.Time{}
	} else if changed {
		// The host lifts this flag exactly when it (re)starts the daemon, so the
		// endpoint may not be bound yet. Keep dial failures quiet until the first
		// successful reply or the grace deadline, whichever comes first.
		s.daemonStarting = true
		s.daemonStartUntil = s.nowFn().Add(s.daemonStartGrace)
	}
	s.mu.Unlock()
	if changed {
		s.notify()
	}
}

// dialFailureIsExpectedLocked reports whether a failed dial is explained by the
// daemon being deliberately absent or still starting up. The start window is
// bounded: once the grace deadline passes the failure is reported for real.
// Callers must hold s.mu.
func (s *SearchController) dialFailureIsExpectedLocked() bool {
	if s.daemonPending {
		return true
	}
	if s.daemonStarting {
		if s.nowFn().Before(s.daemonStartUntil) {
			return true
		}
		s.daemonStarting = false
		s.daemonStartUntil = time.Time{}
	}
	return false
}

// markDaemonReachableLocked clears every start/pending suppression after a
// successful reply proves the daemon is listening. Callers must hold s.mu.
func (s *SearchController) markDaemonReachableLocked() {
	s.daemonPending = false
	s.daemonStarting = false
	s.daemonStartUntil = time.Time{}
}

// ClearIndexState forgets everything this controller learned about the index.
// The UI calls it after the index is deleted, so stale counters cannot outlive
// the files they describe (the daemon is down at that point and would never
// correct them).
func (s *SearchController) ClearIndexState() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.indexing = false
	s.indexedNodes = 0
	s.committedNodes = 0
	s.indexDone = false
	s.indexErr = ""
	s.indexWasScanning = false
	s.indexVolume = ""
	s.indexVolumes = nil
	s.indexElapsedMS = 0
	s.indexWorkers = 0
	s.indexCompletedAt = time.Time{}
	s.lastBuild = indexmeta.BuildSummary{}
	s.hasLastBuild = false
	// Polling is deliberately left running: it is what notices the replacement
	// daemon and repopulates these fields.
	s.mu.Unlock()
	s.notify()
}

// RefreshIndexStatus queries first-scan progress immediately, without waiting
// for a search to return empty. The UI calls it when a window is shown so an
// in-progress first scan is visible from the first frame.
func (s *SearchController) RefreshIndexStatus() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	gen := s.queryGen
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.requestTimeout)
		defer cancel()
		client, err := s.ensureClient(ctx)
		if err != nil {
			// The tray host may still be starting the daemon: report the
			// unreachable state honestly and keep polling so progress appears
			// as soon as it answers. When the host has deliberately left the
			// daemon down (first-run choice, elevated rebuild) there is nothing
			// to report, so only the pending state is kept.
			s.mu.Lock()
			if !s.closed && !s.dialFailureIsExpectedLocked() {
				s.disconnected = true
				s.errMsg = "未连接到本地 Daemon"
			}
			s.mu.Unlock()
			s.notify()
			s.startIndexPolling()
			return
		}
		s.refreshIndexStatus(ctx, client, gen)
	}()
}

// refreshIndexStatus reads index.status once after an empty result so the UI can
// show progress while the daemon is still building its first index.
func (s *SearchController) refreshIndexStatus(ctx context.Context, client SearchClient, gen uint64) {
	ac, ok := client.(indexAdminClient)
	if !ok {
		return
	}
	payload, err := ac.Admin(ctx, "index.status", nil)
	if err != nil {
		return
	}
	var st ipc.IndexStatus
	if json.Unmarshal(payload, &st) != nil {
		return
	}
	s.applyIndexStatus(st, gen)
	if st.Scanning {
		s.startIndexPolling()
	}
}

// startIndexPolling starts one background 1s index.status poller.
func (s *SearchController) startIndexPolling() {
	s.mu.Lock()
	if s.closed || s.indexPollCancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.indexPollCancel = cancel
	s.indexPollGen++
	gen := s.indexPollGen
	interval := s.indexPollInterval
	s.mu.Unlock()

	go s.runIndexPolling(ctx, cancel, gen, interval)
}

func (s *SearchController) runIndexPolling(ctx context.Context, cancel context.CancelFunc, gen uint64, interval time.Duration) {
	defer cancel()
	defer func() {
		s.mu.Lock()
		if s.indexPollGen == gen {
			s.indexPollCancel = nil
		}
		s.mu.Unlock()
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if s.pollIndexOnce(ctx) {
			return
		}
	}
}

// pollIndexOnce refreshes the index state; it returns true when polling should stop.
func (s *SearchController) pollIndexOnce(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, s.requestTimeout)
	defer cancel()

	client, err := s.ensureClient(ctx)
	if err != nil {
		// Keep polling: the tray host may still be starting the daemon. Dial
		// failures stay quiet while the daemon is deliberately absent or within
		// the bounded start window; once that window expires the failure is real
		// and must surface instead of leaving a permanent "loading" state.
		s.mu.Lock()
		report := false
		if !s.closed && s.daemonStarting && !s.dialFailureIsExpectedLocked() {
			s.disconnected = true
			s.errMsg = err.Error()
			report = true
		}
		s.mu.Unlock()
		if report {
			s.notify()
		}
		return false
	}
	ac, ok := client.(indexAdminClient)
	if !ok {
		return true
	}
	payload, err := ac.Admin(ctx, "index.status", nil)
	if err != nil {
		var rpcErr *ipc.RPCError
		if errors.As(err, &rpcErr) {
			// Older daemons reject the op; stop polling instead of spinning.
			return true
		}
		// The daemon went away mid-scan. Drop the connection and keep polling so
		// the supervisor's replacement is picked up, showing the retry state.
		// A pending daemon (paused for an elevated rebuild) is expected to go
		// away, so it must not surface as an error.
		s.dropClient(client)
		s.mu.Lock()
		if !s.closed {
			s.indexing = false
			if !s.dialFailureIsExpectedLocked() {
				s.disconnected = true
				s.errMsg = err.Error()
			}
		}
		s.mu.Unlock()
		s.notify()
		return false
	}
	var st ipc.IndexStatus
	if json.Unmarshal(payload, &st) != nil {
		return true
	}
	s.applyIndexStatus(st, 0)
	return !st.Scanning
}

// applyIndexStatus updates the snapshot and replays the current query once when
// a scan finishes (or when the daemon becomes reachable again). gen == 0 applies
// to the current query generation.
func (s *SearchController) applyIndexStatus(st ipc.IndexStatus, gen uint64) {
	s.mu.Lock()
	if s.closed || (gen != 0 && gen != s.queryGen) {
		s.mu.Unlock()
		return
	}
	wasScanning := s.indexWasScanning
	wasDisconnected := s.disconnected
	s.indexing = st.Scanning
	s.indexedNodes = st.IndexedNodes
	s.committedNodes = st.CommittedNodes
	s.indexDone = st.Done
	s.indexErr = st.LastError
	s.indexVolume = st.CurrentVolume
	s.indexVolumes = append(s.indexVolumes[:0], st.Volumes...)
	s.indexElapsedMS = st.ElapsedMS
	s.indexWorkers = st.Workers
	if st.LastBuild != nil && st.LastBuild.Started() {
		s.lastBuild = *st.LastBuild
		s.hasLastBuild = true
	}
	if st.Scanning {
		s.indexWasScanning = true
	} else if wasScanning && st.Done && s.indexCompletedAt.IsZero() {
		s.indexCompletedAt = s.nowFn()
	}
	// A successful admin reply proves the daemon is reachable now.
	s.disconnected = false
	s.errMsg = ""
	s.markDaemonReachableLocked()
	text, sort, desc := s.queryText, s.sort, s.desc
	replay := !st.Scanning && text != "" && ((wasScanning && st.Done) || wasDisconnected)
	if replay {
		s.indexWasScanning = false
	}
	s.mu.Unlock()

	s.notify()
	if replay {
		s.SetQuery(text, sort, desc)
	}
}

func (s *SearchController) stopIndexPollingLocked() {
	if s.indexPollCancel != nil {
		s.indexPollCancel()
		s.indexPollCancel = nil
		s.indexPollGen++
	}
}

type recordOpenClient interface {
	RecordOpen(ctx context.Context, path string) error
}

type filterRuleClient interface {
	ApplyFilterRule(ctx context.Context, action uint8, targetPath string, nodeID uint32, volID uint16) (uint32, error)
}

// RecordOpen asynchronously notifies the Daemon that path was opened/revealed so Frecency updates.
func (s *SearchController) RecordOpen(path string) {
	if s == nil || path == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.requestTimeout)
		defer cancel()
		cli, err := s.ensureClient(ctx)
		if err != nil || cli == nil {
			return
		}
		if rc, ok := cli.(recordOpenClient); ok {
			_ = rc.RecordOpen(ctx, path)
		}
	}()
}

// ApplyFilterRule asynchronously sends a Fold or HardExclude rule to the Daemon and invokes onDone.
func (s *SearchController) ApplyFilterRule(action uint8, targetPath string, nodeID uint32, volID uint16, onDone func(affected uint32, err error)) {
	if s == nil || targetPath == "" {
		if onDone != nil {
			onDone(0, errors.New("invalid filter rule target"))
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.requestTimeout)
		defer cancel()
		cli, err := s.ensureClient(ctx)
		if err != nil || cli == nil {
			if onDone != nil {
				if err == nil {
					err = errors.New("not connected to daemon")
				}
				onDone(0, err)
			}
			return
		}
		fc, ok := cli.(filterRuleClient)
		if !ok {
			if onDone != nil {
				onDone(0, errors.New("daemon client does not support filter rules"))
			}
			return
		}
		affected, err := fc.ApplyFilterRule(ctx, action, targetPath, nodeID, volID)
		if onDone != nil {
			onDone(affected, err)
		}
	}()
}
