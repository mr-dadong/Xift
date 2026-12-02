package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/ui"
	"github.com/mr-dadong/Xift/internal/version"
)

// daemonEntry and uiEntry are the unified binary's non-CLI roles. They are
// package variables so dispatch can be asserted without starting a daemon
// server, a tray host or a GPU window.
var (
	daemonEntry = daemon.RunMain
	uiEntry     = ui.RunMain
)

// StatusOutput is the structured output of `xift status --json`.
type StatusOutput struct {
	DataDir         string  `json:"data_dir"`
	LiveCount       uint64  `json:"live_count"`
	MemTableEntries int     `json:"memtable_entries"`
	ActiveTier      string  `json:"active_tier"`
	RecommendedTier string  `json:"recommended_tier"`
	BlockCacheBytes int64   `json:"block_cache_bytes"`
	BlockCacheLimit int64   `json:"block_cache_limit_bytes"`
	OpenMs          float64 `json:"open_ms"`
}

// DaemonStatusOutput is the structured output of `xift status --daemon --json`.
type DaemonStatusOutput struct {
	Endpoint        string `json:"endpoint"`
	ProtocolVersion uint16 `json:"protocol_version"`
	LiveCount       uint64 `json:"live_count"`
	ActiveSessions  uint32 `json:"active_sessions"`
	RejectedConns   uint64 `json:"rejected_conns"`
	// WalBytes/WalRotations mirror the daemon's wal.status diagnostics. They are
	// pointers so an older daemon that lacks the operation omits them instead of
	// reporting a misleading zero.
	WalBytes     *int64           `json:"wal_bytes,omitempty"`
	WalRotations *uint64          `json:"wal_rotations,omitempty"`
	WalError     string           `json:"wal_error,omitempty"`
	Watch        *ipc.WatchStatus `json:"watch,omitempty"`
	Index        *ipc.IndexStatus `json:"index,omitempty"`
}

// Run executes the xift CLI with the given arguments and IO streams, returning a process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// Zero arguments means "launch the desktop UI" (double-click semantics).
	// An explicit empty query is still reachable as `xift ""`.
	if len(args) == 0 {
		return uiEntry(nil, stdout, stderr)
	}
	switch args[0] {
	case "daemon":
		return daemonEntry(ctx, args[1:], stdout, stderr)
	case "ui":
		return uiEntry(args[1:], stdout, stderr)
	case "index":
		return runIndex(ctx, args[1:], stdout, stderr)
	case "status":
		return runStatus(ctx, args[1:], stdout, stderr)
	case "snapshot":
		return runSnapshot(ctx, args[1:], stdout, stderr)
	case "l2":
		return runL2(ctx, args[1:], stdout, stderr)
	case "search":
		return runSearch(ctx, args[1:], stdout, stderr)
	case "mcp":
		return runMCP(ctx, args[1:], os.Stdin, stdout, stderr)
	case "service":
		return runService(args[1:], stdout, stderr)
	case "version":
		return runVersion(args[1:], stdout, stderr)
	case "--version", "-version":
		version.Print(stdout, "xift")
		return 0
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	}
	return runSearch(ctx, args, stdout, stderr)
}

func defaultDataDir() string {
	return storage.DefaultDataDir()
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `xift - Cross-platform blazing-fast file search CLI

Usage:
  xift                                Launch the desktop UI (tray host; double-click default)
  xift [search flags] <query...>      Search indexed files (default command)
  xift daemon [flags]                 Run the background daemon over secure local IPC
  xift ui [flags]                     Run the desktop UI role explicitly
  xift index [flags] [dir...]         Build/update read-only local Tier 1 index
                                      (Note: do not run xift index while the daemon is running)
  xift status [flags]                 Display index or Daemon statistics
  xift snapshot export|import|list|remove
                                      Export/import/mount read-only volume snapshots
  xift l2 add|remove|status           Manage the whitelisted L2 content index
  xift mcp [--transport stdio|sse|http]
                                      Serve MCP tools to local AI agents
  xift version [--json]               Print build version, commit, and build time
  xift --version                      Print build version (same as xift version)

Index flags (after the index subcommand):
  --workers <n>       Scan concurrency (0 = throughput-knee default)
  --json              Emit structured JSON stats (includes the workers used)

Daemon flags (after the daemon subcommand):
  --data-dir <dir>    Index data directory
  --endpoint <addr>   Override the per-user IPC endpoint
  --l2                Enable the whitelisted L2 content index
  --watch             Deliver live kernel file events (default: true)
  --first-scan        Build the initial index in the background when empty (default: true)

Query DSL examples:
  xift report 2026 ext:pdf,docx !draft
  xift "*.go | *.rs" path:src
  xift "size:>50mb dm:7d" --json
  xift "in:node_modules lodash"
  xift "all:kernel32" --limit 20
  xift --daemon ext:go --limit 50

Search flags:
  --data-dir <dir>    Index data directory (default: $XIFT_DATA_DIR or user cache dir)
  --daemon            Query the running daemon over secure local IPC (no local fallback)
  --endpoint <addr>   Override Daemon IPC endpoint (used with --daemon)
  --json              Output structured JSON result
  --jsonl             Output newline-delimited JSON (one item per line)
  -0, --zero          Separate paths with NUL byte instead of newline (for xargs -0)
  -c, --count         Print total match count only
  --limit <n>         Maximum results to return (default: 100)
  --offset <n>        Result pagination offset (default: 0)
  --sort <field>      Sort order: relevance | name | size | mtime (default: relevance)
  --desc              Sort descending (for name/size/mtime)
  --sep <char>        Path separator (default: OS native separator)`)
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("xift version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "xift version: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *jsonOut {
		if err := version.WriteJSON(stdout, "xift"); err != nil {
			fmt.Fprintf(stderr, "xift version: %v\n", err)
			return 1
		}
		return 0
	}
	version.Print(stdout, "xift")
	return 0
}

func resolveEndpointDisplay(endpoint string) string {
	if endpoint != "" {
		return endpoint
	}
	if ep, err := ipc.DefaultEndpoint(); err == nil {
		return ep
	}
	return "<default>"
}

func runSearch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("xift", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		dataDir   string
		useDaemon bool
		endpoint  string
		asJSON    bool
		asJSONL   bool
		zeroDelim bool
		countOnly bool
		limit     int
		offset    int
		sortStr   string
		desc      bool
		sepStr    string
	)

	fs.StringVar(&dataDir, "data-dir", defaultDataDir(), "index data directory")
	fs.BoolVar(&useDaemon, "daemon", false, "query the running daemon over IPC")
	fs.StringVar(&endpoint, "endpoint", "", "override Daemon IPC endpoint")
	fs.BoolVar(&asJSON, "json", false, "output structured JSON")
	fs.BoolVar(&asJSONL, "jsonl", false, "output newline-delimited JSON")
	fs.BoolVar(&zeroDelim, "zero", false, "terminate output paths with NUL byte")
	fs.BoolVar(&zeroDelim, "0", false, "terminate output paths with NUL byte")
	fs.BoolVar(&countOnly, "count", false, "output total matched count only")
	fs.BoolVar(&countOnly, "c", false, "output total matched count only")
	fs.IntVar(&limit, "limit", 100, "maximum results to return")
	fs.IntVar(&offset, "offset", 0, "pagination offset")
	fs.StringVar(&sortStr, "sort", "relevance", "sort order: relevance|name|size|mtime")
	fs.BoolVar(&desc, "desc", false, "descending sort order")
	fs.StringVar(&sepStr, "sep", string(os.PathSeparator), "path separator")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			printUsage(stdout)
			return 0
		}
		return 2
	}

	sortOrder, err := query.ParseSortOrder(sortStr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}

	pathSep := byte(os.PathSeparator)
	if len(sepStr) > 0 {
		pathSep = sepStr[0]
	}

	rawQuery := strings.Join(fs.Args(), " ")

	var res *query.SearchResult
	if useDaemon {
		res, err = searchViaDaemon(ctx, endpoint, rawQuery, offset, limit, sortOrder, desc, pathSep, countOnly && !asJSON)
		if err != nil {
			fmt.Fprintf(stderr, "xift: %v\n", err)
			return 1
		}
	} else {
		store, oerr := storage.Open(dataDir, storage.Options{})
		if oerr != nil {
			fmt.Fprintf(stderr, "xift: open index %q: %v\n", dataDir, oerr)
			return 1
		}
		defer store.Close()

		qe := query.NewEngine(store)
		res, err = qe.Search(ctx, rawQuery, query.SearchOptions{
			Offset:  offset,
			Limit:   limit,
			Sort:    sortOrder,
			Desc:    desc,
			PathSep: pathSep,
		})
		if err != nil {
			fmt.Fprintf(stderr, "xift: search failed: %v\n", err)
			return 1
		}
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(stderr, "xift: encode json: %v\n", err)
			return 1
		}
		return 0
	}

	if countOnly {
		fmt.Fprintf(stdout, "%d\n", res.Total)
		return 0
	}

	bw := bufio.NewWriterSize(stdout, 64*1024)
	defer bw.Flush()

	if asJSONL {
		enc := json.NewEncoder(bw)
		enc.SetEscapeHTML(false)
		for i := range res.Items {
			if err := enc.Encode(&res.Items[i]); err != nil {
				fmt.Fprintf(stderr, "xift: encode jsonl: %v\n", err)
				return 1
			}
		}
		return 0
	}

	term := byte('\n')
	if zeroDelim {
		term = 0
	}
	for i := range res.Items {
		_, _ = bw.WriteString(res.Items[i].Path)
		_ = bw.WriteByte(term)
	}
	return 0
}

func searchViaDaemon(
	ctx context.Context,
	endpoint string,
	rawQuery string,
	offset int,
	limit int,
	sortOrder query.SortOrder,
	desc bool,
	pathSep byte,
	countOnly bool,
) (*query.SearchResult, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 100
	}
	epDisplay := resolveEndpointDisplay(endpoint)
	cli, err := ipc.Dial(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("connect daemon %s: %w", epDisplay, err)
	}
	defer cli.Close()

	meta, err := cli.QueryStart(ctx, rawQuery, uint8(sortOrder), desc, pathSep)
	if err != nil {
		return nil, fmt.Errorf("daemon query %s: %w", epDisplay, err)
	}
	defer func() { _ = cli.Cancel(meta.SessionID) }()

	if countOnly {
		return &query.SearchResult{
			Query:       rawQuery,
			Total:       int(meta.Total),
			Returned:    0,
			Offset:      offset,
			Limit:       limit,
			CostMs:      float64(meta.CostMicros) / 1000.0,
			Incremental: meta.Incremental,
			Warnings:    meta.Warnings,
			Items:       []query.ResultItem{},
		}, nil
	}

	capHint := int(meta.Retained) - offset
	if capHint < 0 {
		capHint = 0
	}
	if capHint > limit {
		capHint = limit
	}
	items := make([]query.ResultItem, 0, capHint)
	curOff := offset
	remaining := limit
	for remaining > 0 && uint64(curOff) < uint64(meta.Retained) {
		batch := remaining
		if batch > ipc.MaxViewportLimit {
			batch = ipc.MaxViewportLimit
		}
		vp, err := cli.FetchViewport(ctx, meta.SessionID, uint32(curOff), uint16(batch))
		if err != nil {
			return nil, fmt.Errorf("daemon fetch viewport %s: %w", epDisplay, err)
		}
		for i := range vp.Rows {
			r := &vp.Rows[i]
			fromFolded := (r.Flags & ipc.RowFlagFromFoldedScan) != 0
			cleanFlags := r.Flags &^ ipc.RowFlagFromFoldedScan
			var hls []query.HighlightRange
			if len(r.Highlights) > 0 {
				hls = make([]query.HighlightRange, len(r.Highlights))
				for j, h := range r.Highlights {
					hls[j] = query.HighlightRange{Start: int(h.Start), End: int(h.End)}
				}
			}
			items = append(items, query.ResultItem{
				NodeID:         r.NodeID,
				Path:           r.Path,
				Name:           r.Name,
				Flags:          cleanFlags,
				ExtID:          r.ExtID,
				VolID:          r.VolID,
				IsDir:          (cleanFlags & storage.FlagDir) != 0,
				Folded:         (cleanFlags & storage.FlagFolded) != 0,
				System:         (cleanFlags & storage.FlagSystem) != 0,
				FromFoldedScan: fromFolded,
				Size:           r.Size,
				ModTime:        r.ModTime,
				Score:          r.Score,
				Highlights:     hls,
			})
		}
		if len(vp.Rows) < batch {
			break
		}
		curOff += len(vp.Rows)
		remaining -= len(vp.Rows)
	}

	return &query.SearchResult{
		Query:       rawQuery,
		Total:       int(meta.Total),
		Returned:    len(items),
		Offset:      offset,
		Limit:       limit,
		CostMs:      float64(meta.CostMicros) / 1000.0,
		Incremental: meta.Incremental,
		Warnings:    meta.Warnings,
		Items:       items,
	}, nil
}

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("xift status", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		dataDir   string
		useDaemon bool
		endpoint  string
		asJSON    bool
	)
	fs.StringVar(&dataDir, "data-dir", defaultDataDir(), "index data directory")
	fs.BoolVar(&useDaemon, "daemon", false, "query the running daemon status over IPC")
	fs.StringVar(&endpoint, "endpoint", "", "override Daemon IPC endpoint")
	fs.BoolVar(&asJSON, "json", false, "output JSON")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if useDaemon {
		epDisplay := resolveEndpointDisplay(endpoint)
		cli, err := ipc.Dial(ctx, endpoint)
		if err != nil {
			fmt.Fprintf(stderr, "xift status: connect daemon %s: %v\n", epDisplay, err)
			return 1
		}
		defer cli.Close()

		st, err := cli.Status(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "xift status: daemon %s: %v\n", epDisplay, err)
			return 1
		}
		out := DaemonStatusOutput{
			Endpoint:        epDisplay,
			ProtocolVersion: st.ProtocolVersion,
			LiveCount:       st.LiveCount,
			ActiveSessions:  st.ActiveSessions,
			RejectedConns:   st.RejectedConns,
		}
		if payload, aerr := cli.Admin(ctx, "watch.status", nil); aerr == nil {
			var ws ipc.WatchStatus
			if json.Unmarshal(payload, &ws) == nil {
				out.Watch = &ws
			}
		}
		if payload, aerr := cli.Admin(ctx, "index.status", nil); aerr == nil {
			var is ipc.IndexStatus
			if json.Unmarshal(payload, &is) == nil {
				out.Index = &is
			}
		}
		if payload, aerr := cli.Admin(ctx, "wal.status", nil); aerr == nil {
			var ws struct {
				WALBytes     int64  `json:"wal_bytes"`
				WALRotations uint64 `json:"wal_rotations"`
				WALError     string `json:"wal_error"`
			}
			if json.Unmarshal(payload, &ws) == nil {
				out.WalBytes = &ws.WALBytes
				out.WalRotations = &ws.WALRotations
				out.WalError = ws.WALError
			}
		}
		if asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(out); err != nil {
				fmt.Fprintf(stderr, "xift status: encode json: %v\n", err)
				return 1
			}
			return 0
		}
		fmt.Fprintf(stdout, "Endpoint:         %s\n", out.Endpoint)
		fmt.Fprintf(stdout, "ProtocolVersion:  %d\n", out.ProtocolVersion)
		fmt.Fprintf(stdout, "LiveCount:        %d\n", out.LiveCount)
		fmt.Fprintf(stdout, "ActiveSessions:   %d\n", out.ActiveSessions)
		fmt.Fprintf(stdout, "RejectedConns:    %d\n", out.RejectedConns)
		if out.WalBytes != nil {
			fmt.Fprintf(stdout, "WALBytes:         %d\n", *out.WalBytes)
		}
		if out.WalRotations != nil {
			fmt.Fprintf(stdout, "WALRotations:     %d\n", *out.WalRotations)
		}
		if out.WalError != "" {
			fmt.Fprintf(stdout, "WALRotateError:   %s\n", out.WalError)
		}
		if out.Watch != nil {
			writeWatchStatus(stdout, out.Watch)
		}
		if out.Index != nil {
			fmt.Fprintf(stdout, "IndexScanning:    %t\n", out.Index.Scanning)
			fmt.Fprintf(stdout, "IndexDone:        %t\n", out.Index.Done)
			fmt.Fprintf(stdout, "IndexedNodes:     %d\n", out.Index.IndexedNodes)
			if out.Index.CommittedNodes > 0 {
				fmt.Fprintf(stdout, "CommittedNodes:   %d\n", out.Index.CommittedNodes)
			}
			if out.Index.CurrentVolume != "" {
				fmt.Fprintf(stdout, "IndexVolume:      %s\n", out.Index.CurrentVolume)
			}
			if out.Index.LastError != "" {
				fmt.Fprintf(stdout, "IndexLastError:   %s\n", out.Index.LastError)
			}
			for _, v := range out.Index.Volumes {
				if v.Reason != "" {
					fmt.Fprintf(stdout, "IndexMode %-7s %s (reason: %s)\n", v.Root, v.Mode, v.Reason)
					continue
				}
				fmt.Fprintf(stdout, "IndexMode %-7s %s\n", v.Root, v.Mode)
			}
		}
		return 0
	}

	store, err := storage.Open(dataDir, storage.Options{})
	if err != nil {
		fmt.Fprintf(stderr, "xift status: open index %q: %v\n", dataDir, err)
		return 1
	}
	defer store.Close()

	st := store.OpenStats()
	cacheUsed, cacheLimit := store.BlockCacheStats()
	out := StatusOutput{
		DataDir:         dataDir,
		LiveCount:       store.LiveCount(),
		MemTableEntries: store.MemTableEntryCount(),
		ActiveTier:      store.ActiveTier().String(),
		RecommendedTier: store.RecommendedTier().String(),
		BlockCacheBytes: cacheUsed,
		BlockCacheLimit: cacheLimit,
		OpenMs:          float64(st.OpenDuration.Microseconds()) / 1000.0,
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "xift status: encode json: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "DataDir:          %s\n", out.DataDir)
	fmt.Fprintf(stdout, "LiveCount:        %d\n", out.LiveCount)
	fmt.Fprintf(stdout, "MemTableEntries:  %d\n", out.MemTableEntries)
	fmt.Fprintf(stdout, "ActiveTier:       %s\n", out.ActiveTier)
	fmt.Fprintf(stdout, "RecommendedTier:  %s\n", out.RecommendedTier)
	fmt.Fprintf(stdout, "BlockCacheBytes:  %d / %d\n", out.BlockCacheBytes, out.BlockCacheLimit)
	fmt.Fprintf(stdout, "ColdStartMs:      %.2f\n", out.OpenMs)
	return 0
}

// writeWatchStatus renders the per-volume watch state. A volume whose index lags
// the disk prints its reason on the same line, because "stale" without a reason
// is exactly the kind of half-truth this field exists to avoid.
func writeWatchStatus(out io.Writer, s *ipc.WatchStatus) {
	fmt.Fprintf(out, "WatchEnabled:     %t\n", s.Enabled)
	for _, v := range s.Volumes {
		if v.StaleReason != "" {
			fmt.Fprintf(out, "WatchVol %d:       %s (cursor %d, stale: %s)\n", v.VolID, v.State, v.Cursor, v.StaleReason)
			continue
		}
		fmt.Fprintf(out, "WatchVol %d:       %s (cursor %d)\n", v.VolID, v.State, v.Cursor)
	}
}
