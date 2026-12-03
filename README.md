<div align="center">

<img src="assets/icons/xift.svg" alt="Xift logo" width="128" height="128" />

# Xift

### ⚡ Sift a hundred million files in milliseconds. Cross-platform. Pure Go. Zero CGO.

**English** · [简体中文](README.zh-CN.md)

[![CI](https://github.com/mr-dadong/Xift/actions/workflows/ci.yml/badge.svg)](https://github.com/mr-dadong/Xift/actions/workflows/ci.yml)
[![Release](https://github.com/mr-dadong/Xift/actions/workflows/release.yml/badge.svg)](https://github.com/mr-dadong/Xift/actions/workflows/release.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/mr-dadong/Xift?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![CGO](https://img.shields.io/badge/CGO__ENABLED-0-00ADD8?logo=go&logoColor=white)](#-the-seven-iron-laws)
[![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)](#-installation)
[![Arch](https://img.shields.io/badge/arch-amd64%20%7C%20arm64-success)](#-installation)

<br/>

<table>
<tr>
<td align="center" width="200"><h3>⚡ 3.62 ms</h3><sub>hot query over 1M nodes</sub></td>
<td align="center" width="200"><h3>🧠 0 allocs</h3><sub>10.24 ns per name match</sub></td>
<td align="center" width="200"><h3>🦫 0 lines of C</h3><sub>Pure Go, <code>CGO_ENABLED=0</code></sub></td>
</tr>
</table>

</div>

---

## 🤔 Why Xift?

Everything is legendary on Windows, but it's Windows-only, keeps the whole index in RAM, and fills your results with `node_modules` junk. Spotlight and `locate` are either slow, opaque, or stale.

**Xift is built differently:** a columnar, `mmap`-backed, zero-GC search engine that **refuses to index garbage in the first place**, works the same way on all three desktop OSes, and is designed to scale to **100M+ files under a fixed memory ceiling** without ever running out of memory.

<table>
<tr>
<td width="33%" valign="top">

### 🚀 Ridiculously fast
Multi-core sharded scanning over a 16-byte, pointer-free `HotNode` column. Incremental narrowing reuses the previous result set, so each keystroke costs **< 0.5 ms**.

</td>
<td width="33%" valign="top">

### 🧹 Noise-free by default
`node_modules`, `.git`, `target`, `.venv`, browser caches… pruned or **folded into a single directory node** right at the collector. Running `npm install` writes **zero** index entries.

</td>
<td width="33%" valign="top">

### 🪶 Featherweight
Hot/cold columnar split + `mmap` means file sizes and timestamps never enter RAM until they're about to be drawn on screen. The OS can reclaim index pages for free.

</td>
</tr>
<tr>
<td valign="top">

### 🌍 Truly cross-platform
NTFS MFT + USN Journal on Windows, `getattrlistbulk` + FSEvents on macOS, `getdents64` + `fanotify`/`inotify` on Linux, all in **Pure Go**.

</td>
<td valign="top">

### 🔒 Least privilege
The daemon is **strictly read-only** on your disk. All destructive operations happen in the unprivileged client. IPC is locked to the current user (DACL / `SO_PEERCRED`).

</td>
<td valign="top">

### 🧱 Never OOM
Below 5M files: `mmap` columns. Above that: an LSM + Trigram engine behind a **fixed-budget LRU block cache** (planned). RAM stays flat while your disk grows.

</td>
</tr>
</table>

---

## 📊 Benchmarks

> Measured with `CGO_ENABLED=0` on commodity desktop hardware. Reproduce them with the commands in [Development](#-development).

| Scenario | Result | Target |
| :--- | ---: | ---: |
| Hot query, full multi-core scan, **1,000,000 nodes** | **3.62 ms** | < 10 ms |
| Incremental narrowing (next keystroke) | **< 0.5 ms** | < 2 ms |
| Cold-column lookups per viewport | **1** | viewport only |
| ASCII case-fold match (`BenchmarkMatchASCIIFoldZeroAlloc`) | **10.24 ns/op · 0 B/op · 0 allocs/op** | 0 allocs |
| Cross-compile matrix (win/linux/darwin × amd64/arm64) | **6 / 6 green** | 6 / 6 |
| Data races under `-race` (storage / query / cli) | **0** | 0 |

### 🗄️ Tier 2 (disk LSM + trigram) — measured with `xift-bench`

`CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 1000000 -dirs 100000 -queries 30` on Windows 11 + NVMe:

| Metric | Result |
| :--- | ---: |
| Build 1.1M nodes (Dense Tier 2 segment) | **2.92 s** |
| Index size on disk | **120.8 MiB** |
| Cold start (reopen) | **1.5 ms** |
| Selective query p50 / p95 | **< 0.01 ms / 1.5 ms** |
| Wide-match synthetic query p50 / p95 | **4.9 / 6.1 ms** (≈100k hits, bounded Top-K) |
| Query-time RSS (96 MiB cache cap) | **28.9 MiB** |
| Build peak RSS | **463 MiB** |

> The wide-match number is a deliberately adversarial synthetic corpus where 10% of all names share one token; Tier 2 bounds wide matches with Top-K and flags them `truncated`.

### 🎯 Design SLAs

| Dimension | Tier 1 · ~1M effective files | Tier 2 · 100M files | Everything (reference) |
| :--- | :--- | :--- | :--- |
| Engine | Columnar hot column + `mmap` | LSM segments + Trigram + LRU | Full in-memory linear scan |
| Cold start | `< 0.5 s` | `< 1.0 s` | tens of seconds |
| First-keystroke latency | `5–10 ms` | `5–25 ms` | stutters at 100M |
| Change visible in results | `< 300 ms` | `< 300 ms` | ~100–500 ms |
| Daemon RSS | **~35–65 MB** | **hard cap, e.g. 128 MB** | ~240 MB / 6–10 GB |
| Idle / build-storm CPU | `~0.0%` / `< 0.5%` | `~0.0%` / `< 3%` | heavy re-indexing |

---

## 🏗️ Architecture

```mermaid
flowchart TD
    subgraph Clients["🧑 Clients (unprivileged)"]
        UI["MyGo Native GPU UI"]
        CLI["xift CLI"]
        MCP["MCP Server / Local API"]
    end

    subgraph IPC["🔐 Secure local IPC"]
        Pipe["Named Pipe + DACL / Unix Socket + SO_PEERCRED"]
    end

    subgraph Daemon["⚙️ xift daemon (read-only on disk)"]
        Query["DSL Parser → Sharded Scanner → Ranker"]
        Storage["MemTable + mmap Columns (hot.col · names.col)"]
        Cold["Cold columns: sizes.col · mtimes.col"]
        Batcher["150 ms micro-batcher & canceller"]
        Pruner["3-level Pruner (PrunedDirSet, O(1))"]
        Providers["Pure Go providers: MFT/USN · FSEvents · fanotify"]
    end

    UI --> Pipe
    CLI --> Pipe
    MCP --> Pipe
    Pipe --> Query
    Query --> Storage
    Query -. "viewport rows only" .-> Cold
    Providers --> Pruner --> Batcher --> Storage
```

### 🧬 The 16-byte heart

```go
// HotNode: 16 bytes, no pointers, noscan; the GC never looks at it.
type HotNode struct {
    NameOff   uint32 // offset into names.col
    ParentIdx uint32 // parent directory NodeID
    NameLen   uint16 // UTF-8 length of the name
    Flags     uint16 // IsDir | Deleted | Hidden | Folded | System | ...
    ExtID     uint16 // interned extension → O(1) ext: filter
    VolID     uint16 // volume ID
}
```

Moving a directory with **500,000 children** means rewriting **one `uint32`**. Deleting a file in Tier 2 means flipping **one bit**.

### 🗄️ Tier 2 storage (≥ 5M live nodes)

Above 5M live nodes (or in low-memory mode) new segments switch to the Tier 2 layout: trigram/bigram inverted sidecars (pinyin-initials indexed in a separate namespace), front-coded name blocks, and **block-cache-only reads** — no whole-file `mmap`, so resident memory is bounded by the 96 MiB sharded LRU cache (default, configurable) regardless of index size. Live changes only touch the MemTable and tombstone bits; a low-priority background worker rebuilds Tier 1 segments into Tier 2 and merges the oldest segments once there are more than eight. Fuzzy (discrete-subsequence) matching is intentionally Tier 1 only: trigram postings cannot bound it without a scan.

Build memory is bounded too: `BuildBudgetBytes` (2 GiB by default) caps one segment's build state — names spill to fold-sorted runs and inverted postings spill per gram, both merged at finish. Volumes above `DenseSegmentNodes` (10M by default) are committed as multiple segments, and tiered compaction only kicks in past 32 segments or 4 GiB of committed segments.

Tier 2 interactive queries use **bounded Top-K**: at most 8192 matches are verified by default (`SearchOptions.CandidateBudget`). Beyond that the result is flagged `Truncated` and `Total` degrades to a confirmed-hit lower bound; call `Engine.Count` when an exact total is required (it ignores the budget and may be slower). Tier 1 scans in-memory/`mmap` columns in full, so its semantics are unchanged.

### 🌪️ Storm-proof event pipeline

```mermaid
flowchart LR
    OS["Kernel events"] --> Gate{"PrunedDirSet<br/>O(1) gate"}
    Gate -- "inside node_modules" --> Drop1["🗑️ dropped: 0 locks, 0 allocs"]
    Gate -- "pass" --> Ring["RingBuffer 65536"]
    Ring --> Win["150 ms window"]
    Win -- "Create → Modify → Delete" --> Drop2["🗑️ cancelled out"]
    Win -- "N × Modify" --> One["1 × ModifyMeta"]
    Win -- "backlog > 80%" --> Rescan["bounded RescanDir"]
    One --> Mem["MemTable (visible < 300 ms)"]
```

> `npm install` writes 80,000 files → **1** index record (the top-level `node_modules` folder). The other 79,999 events die at the gate.

---

## 🛡️ The Seven Iron Laws

| # | Law | What it buys you |
| :-: | :--- | :--- |
| 1 | **Dual-process privilege split** | Daemon is read-only; the UI does destructive ops as you |
| 2 | **Prune at the source, fold dependencies** | `HardExclude` / `Fold` / `SoftDemote`, intercepted in O(1) |
| 3 | **Columnar hot/cold split** | Names stay hot; sizes and mtimes stay on disk |
| 4 | **Adaptive dual-tier storage** | `mmap` below 5M files, LSM + Trigram + LRU above. Never OOM |
| 5 | **Zero-GC heap** | Flat, pointer-free (`noscan`) structures on every hot path |
| 6 | **Kernel push + 150 ms cancellation** | No polling, ever. Transient file storms cancel themselves out |
| 7 | **Viewport virtualization & zero CGO** | Clients fetch only the 50–100 visible rows; `import "C"` is banned |

---

## 📦 Installation

### Prebuilt binaries

Grab the archive for your platform from [**Releases**](https://github.com/mr-dadong/Xift/releases). Every asset ships with a `.sha256` and a combined `checksums.txt`.

| OS | amd64 | arm64 | Packages |
| :--- | :-: | :-: | :--- |
| 🪟 Windows | ✅ `.zip` | ✅ `.zip` | portable |
| 🍎 macOS | ✅ `.zip` | ✅ `.zip` | portable |
| 🐧 Linux | ✅ `.tar.gz` | ✅ `.tar.gz` | `.deb` · `.rpm` |

Every archive and Linux package contains one program, `xift`, which carries all
three roles: CLI search, the resident daemon (`xift daemon`) and the MyGo desktop
UI (`xift ui`, also the zero-argument default).

| Invocation | Purpose |
| :--- | :--- |
| `xift` | launch the desktop UI tray host (double-click default) |
| `xift daemon` | resident index with live kernel file events |
| `xift index` / `xift search` / `xift mcp` | command-line indexing, search and MCP server |

> **Upgrading from v0.1.0:** the `xift-daemon` and `xift-ui` executables are gone.
> Use `xift daemon` and `xift ui` instead (no compatibility aliases).

Zero-argument launches are self-contained: the tray host adopts a running daemon or
starts `xift daemon` itself, and a fresh data directory is indexed in the background
on first run. `xift status --daemon` reports progress (`scanning`, `indexed_nodes`,
`current_volume`), and searches keep answering while that first scan is running.

Check the build you are running (works without an index or a running daemon):

```bash
xift --version          # xift version 0.2.1 (commit abc1234, built 2026-12-02T12:00:00Z)
xift version --json     # {"name":"xift","version":"0.2.1","commit":"abc1234","build_date":"..."}
```

```bash
# Debian / Ubuntu
sudo dpkg -i xift_*_amd64.deb

# Fedora / RHEL / Rocky
sudo rpm -i xift-*.x86_64.rpm
```

### From source

```bash
go install github.com/mr-dadong/Xift/cmd/xift@latest
```

Source builds report `0.2.1-dev` instead of a tagged version because no release metadata is injected; only the prebuilt artifacts carry the released version.

No C toolchain needed. Ever.

---

## 🚀 Quick Start

```bash
# 1. Desktop UI: double-click the executable, or run it with no arguments.
#    On first run the tray host starts the daemon and builds the index in the background.
xift                    # tray host + global hotkeys + managed daemon

# 2. Search (results keep growing while the first index is still scanning)
xift report 2026 ext:pdf,docx !draft

# 3. Inspect the index, the recommended storage tier, and first-scan progress
xift status
xift status --daemon    # includes scanning/done, indexed_nodes, current_volume

# 4. CLI-only indexing remains available (do not run it while the daemon is up)
xift index ~
xift ""                 # escape hatch: run an explicit empty-query search
```

### 🔎 Query DSL cheat sheet

| Query | Meaning |
| :--- | :--- |
| `report 2026` | space = **AND** |
| `"*.go \| *.rs"` | `\|` = **OR**, wildcards `*` `?` |
| `ext:pdf,docx` | extension set, O(1) `ExtID` match |
| `size:>50mb dm:7d` | size / modified-date filters (cold columns, candidates only) |
| `path:src/engine` | match against the full path |
| `!node_modules !draft` | exclude |
| `(a \| b) c` | grouping |
| `type:file` / `type:dir` | node type |
| `in:node_modules lodash` | peek **inside** a folded dependency dir, on demand, no index pollution |
| `all:kernel32` / `sys:` | lift the system-file demotion |
| `content:"mutex"` | L2 body filter (whitelisted dirs only), **ANDed** with every other condition |

### 📝 L2 content search & offline volume snapshots

L1 indexes names and metadata only. Opt in per directory to a separate L2
full-text index of UTF-8 text/code (≤ 4 MiB per file, trigram postings plus exact
substring verification):

```bash
xift l2 add ~/code          # whitelist a directory; a running daemon scans and indexes it right away
xift l2 status --json       # roots, indexed docs, skip counters, disk usage/cap, paused
xift l2 remove ~/code
xift 'content:"mutex" ext:go'   # body filter ANDed with all L1 conditions
```

- `content:` returns file-level rows only — no line numbers, snippets or body highlights.
- Folded/excluded paths (`node_modules`, `.git`, build output) are skipped exactly as in L1.
- Changes become visible within 60 s (3 s debounce); indexing never blocks L1 queries.
- The daemon builds the first index from its own L1 scan; no host-side path resolver is needed.
- An index written by an older version is renamed to `l2.v1.bak` on open and rebuilt from scratch.
- Without a whitelist or with L2 disabled, a `content:` query returns an empty result **plus a warning** instead of silently ignoring the filter.
- Budgets: 16 MiB L2 block cache (independent of L1), 4 GiB content-index disk cap (ingestion pauses at the cap), 4 MiB per file.
- Enable it on the daemon with `xift daemon --l2` (off by default; without the flag no whitelisted directory is read). With the default live watch on, whitelisted changes reach the content index within 60 s.
- The whitelist is re-checked at start-up only for volumes whose index could not be resumed (elsewhere the downtime's events are replayed instead), and that pass is incremental: files whose indexed path and modification time still match the disk are skipped without reading them, and the count shows up as `unchanged` in `xift l2 status`. Re-indexing a document retires its previous copy, so hits never multiply across restarts.
- Live content updates do not depend on the event source carrying a path: even when kernel events supply only a parent identifier and a file name (Windows USN Journal), the daemon resolves the path before writing, so creates, modifies, deletes and renames all apply.
- When event backlog passes halfway the live watch degrades to a directory-level rescan. A failed rescan does not advance that volume's cursor, and the error is reported in `xift status --daemon --json` under `watch.volumes[].last_error`. With `--watch=false` the index stays at its start-up state.
- Restart catch-up depends on what the kernel can offer. On volumes with a change journal (Windows NTFS while elevated, macOS FSEvents) a restart resumes from the persisted position and replays what happened while the daemon was off. Elsewhere (all of Linux, Windows without elevation) no history exists, so the daemon reports the volume as `stale` under `watch.volumes[].stale_reason` (`no_journal`, `unclean_shutdown`, or `unknown_previous_run`) and rebuilds it in the background instead of claiming it is current. The rebuild folds the fresh scan into the index as it goes and only removes entries that no longer exist once the scan is done, so the volume's existing results stay searchable throughout - it is never blanked.

A volume snapshot is a portable, read-only materialization of one volume's rows
that keeps working after the drive is unplugged:

```bash
xift snapshot export --volume 1 --out D:\snap-vol1 --label backups
xift snapshot import D:\snap-vol1
xift snapshot list --json
xift snapshot remove 1
```

Packages carry a `snapshot.json` manifest with per-file crc32c checksums; a
corrupt or incomplete package is rejected before mounting. Mounted rows appear
in normal queries labelled `snapshot_vol` / `offline: true`, and are never
compacted, tombstoned or written by the daemon.

The daemon subscribes to each volume's kernel change journal and applies events
in 150 ms micro-batches, so name changes are visible in well under 300 ms. The
journal cursor is persisted per volume and resumed after a restart; if the
journal wrapped, that volume is rebuilt in the background while queries keep
serving. Volume hot-plug is not detected yet — restart the daemon to pick up a
new volume.

### 🤖 AI agents: MCP server & Go SDK

The daemon's index is available to local AI agents through a Model Context
Protocol server, and to Go programs through a small typed SDK.

```bash
# stdio: the client launches the server as a child process
xift mcp --transport stdio

# local HTTP: both legacy SSE and Streamable HTTP on one loopback port
xift mcp --transport http --addr 127.0.0.1:7331
```

Only `127.0.0.1`, `::1` and `localhost` are accepted. Requests carrying a
non-loopback `Origin` are rejected with `403`.

| Endpoint | Transport |
| :--- | :--- |
| `POST /mcp`, `DELETE /mcp` | Streamable HTTP (session id via `Mcp-Session-Id`; `GET /mcp` returns `405`) |
| `GET /sse`, `POST /message?sessionId=…` | Legacy SSE |

Tools exposed by the server:

| Tool | Parameters | Returns |
| :--- | :--- | :--- |
| `search_files` | `query` (required), `limit` 1–100, `offset`, `sort`, `desc` | path, name, `is_dir`, size, mtime, score |
| `search_content` | `query` (required, at least 3 characters), `limit` 1–50, `context_lines` 0–5 | path plus matching line numbers and snippets |
| `get_recent_files` | `limit` 1–100, `days` 1–3650, optional `path` prefix | newest-first file rows |

`search_content` needs the daemon's L2 index: start `xift daemon --l2` and add a
root with `xift l2 add <dir>`. Snippets are read from the original file (at most
1 MiB and 5 matches per file), so the MCP process must be able to read the
matched files. If the daemon is not running, the server still starts and tool
calls return an error naming the endpoint.

Example client configuration (Claude Code):

```bash
claude mcp add xift -- xift mcp --transport stdio
```

Go SDK:

```go
import (
    "context"

    "github.com/mr-dadong/Xift/pkg/sdk"
)

client, err := sdk.Dial(ctx, sdk.Options{}) // empty endpoint = per-user default
if err != nil {
    return err
}
defer client.Close()

res, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{
    Query: "report ext:pdf",
    Limit: 20,
    Sort:  sdk.SortMTime,
    Desc:  true,
})
```

`SearchFiles` pages through the daemon viewport automatically. Query calls on
one client are serialized because the daemon allows one active session per
connection; `Status` and other stateless calls stay parallel.

### 🖥️ Desktop UI (`xift ui`)

Double-click the executable (no arguments) or use the explicit role. The tray host
now owns the local daemon lifecycle: it adopts an already-running `xift daemon` or
starts one itself (default data directory, no console window on Windows). A fresh
index is built in the background, and the window shows `building index · N items`
instead of a connection error while that scan runs. Terminal launches keep their
console; double-click launches hide the leftover one.

```bash
# 1. Double-click xift, or run it with no arguments:
#    tray host + main window + managed daemon + first index in the background
xift

# 2. Optional: run the daemon yourself (the tray host adopts it)
xift daemon             # live watch on by default; --watch=false for a static index
                        # --first-scan=false disables the automatic first index

# 3. Desktop search UI roles
xift ui                 # explicit role, opens the main window
xift ui -mode tray      # stay resident in the tray, no window
xift ui -mode tray      # starts resident in the system tray
```

| Binding | Action |
| :--- | :--- |
| `Ctrl+Alt+Space` | Global shortcut to focus/open the main window (configurable in Settings) |

The shortcut is stored in `settings.json` in the data directory and can be changed
from the in-window Settings button; a change takes effect immediately.
| `↑` / `↓` | Move selection within retained search results |
| `Enter` | Open selected file with default OS application (also records Frecency) |
| `Ctrl+Enter` | Reveal selected file in OS file manager (also records Frecency) |
| `Tab` | Toggle non-blocking split preview pane (code/text, Markdown, images, `.zip`/`.tar.gz`, PDF metadata) |
| `Right-Click` | Open native context menu (Open, Reveal, Copy Path/Name, Preview, Fold Parent Dir, Exclude Path) |
| `Drag` | Drag a result row directly into external desktop apps |
| `Esc` | Hide window to tray (after 30 s hidden, the window worker exits to release GPU/driver memory while the tray host stays resident) |

**Platform notes:**
- **Windows**: Uses Win32 global hotkeys and notification-area tray. If another app holds a shortcut, Xift reports which binding failed and keeps the tray entry working.
- **macOS**: Uses menu bar tray and Cocoa global hotkeys. Grant Accessibility / Input Monitoring permission if macOS restricts global shortcuts; conflicting bindings are surfaced in the window banner.
- **Linux (X11 / Wayland)**: On X11, grabs keys directly; on Wayland, requests bindings through the `xdg-desktop-portal` GlobalShortcuts portal (declined or remapped bindings update the in-window notice). Tray uses StatusNotifierItem and falls back gracefully if no tray host is present.

### 🧰 Plays well with Unix

```bash
xift ext:log "size:>100mb" -0 | xargs -0 rm -i        # NUL-separated paths
xift "*.go" path:internal --count                    # just the number
xift dm:1d --jsonl | jq -r '.path'                   # stream JSON lines
xift ext:mp4 --sort size --desc --limit 10           # top 10 biggest videos
xift --daemon ext:go --limit 50                      # query the running daemon over IPC
```

<details>
<summary><b>All search flags</b></summary>

```text
--data-dir <dir>    Index data directory (default: $XIFT_DATA_DIR or user cache dir)
--daemon            Query the running xift daemon over secure local IPC (no local fallback)
--endpoint <addr>   Override Daemon IPC endpoint (used with --daemon)
--json              Output structured JSON result
--jsonl             Output newline-delimited JSON (one item per line)
-0, --zero          Separate paths with NUL byte instead of newline (for xargs -0)
-c, --count         Print total match count only
--limit <n>         Maximum results to return (default: 100)
--offset <n>        Result pagination offset (default: 0)
--sort <field>      Sort order: relevance | name | size | mtime (default: relevance)
--desc              Sort descending (for name/size/mtime)
--sep <char>        Path separator (default: OS native separator)
```

</details>

---

## 🗺️ Roadmap

| Phase | Scope | Status |
| :--- | :--- | :-: |
| **0 · Spike** | MyGo `ui.List` 3M-row stress demo · Pure Go MFT scan + two-pass pruning | ✅ |
| **1 · Tier 1 engine** | Columnar storage + `mmap` + MemTable + WAL · 3-level pruner · 3 OS providers · 150 ms batcher · query DSL · CLI | ✅ |
| **2 · Native UI** | Secure IPC & viewport RPC · single main window · Fuzzy / Pinyin / Frecency · icon atlas · native context menu & drag-out · previews | ✅ |
| **3 · 100M+ & ecosystem** | Tier 2 LSM + Trigram + fixed-budget LRU · full-text for whitelisted dirs · offline volume snapshots · MCP server | 🔭 |

---

## 🧑‍💻 Development

```bash
git clone https://github.com/mr-dadong/Xift.git && cd Xift

# Enable the commit-identity allowlist hook (legacy noreply / unrelated addresses are rejected)
git config core.hooksPath .githooks

# Build for the host: Windows artifacts are GUI-subsystem (see the note below)
make dist
make check-subsystem   # fails if dist/xift.exe drifted back to console subsystem

# Unit tests: always CGO-free
CGO_ENABLED=0 go test ./...

# Race detector (needs CGO only for the detector itself)
CGO_ENABLED=1 go test -race -count=1 ./internal/...

# Benchmarks
CGO_ENABLED=0 go test -run '^$' -bench . -benchmem ./internal/query/...

# Tier 2 end-to-end synthetic benchmark (build / disk / cold start / latency / RSS)
CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 1000000 -dirs 100000 -queries 30
CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 100000000 -dirs 10000000 -queries 50
#   extra flags: -data-dir <dir> -keep -tier2=false -cache-bytes <n> -terms 'a|b' -json
```

### Windows: the artifact is a GUI-subsystem binary with resources

The Windows binary also carries its icon and version metadata. Xift builds with
plain `go build`, so `cmd/xift-winres` generates a `.syso` resource object from
`assets/icons/xift.ico`; the Go linker picks it up from the main package. It runs
on any host (including the Linux release runners) and adds no dependency.

### Windows: the artifact is a GUI-subsystem binary

The single `xift` binary also carries the desktop UI role, so Windows builds link
with `-H=windowsgui`. A console-subsystem image would open a terminal window on
every double-click — under `conhost`, and under Windows Terminal (ConPTY) as
well. The CLI role compensates at runtime: it reattaches to the parent console
(`AttachConsole(ATTACH_PARENT_PROCESS)`) unless the launch came from a desktop
shell or the parent already handed it a pipe, which keeps terminal output,
pipelines and redirection working.

Platform note: PowerShell does not redirect a GUI-subsystem process's own writes
to a file (`xift --version > out.txt` yields an empty file), while `cmd.exe` and
POSIX shells do. This is PowerShell's own behaviour for GUI-subsystem children,
not something Xift can change; use `| Out-File` or run such commands from `cmd`.

<details>
<summary><b>Repository layout</b></summary>

```text
Xift/
├── cmd/
│   ├── xift/              # single product binary: CLI + `daemon` + `ui` roles
│   ├── xift-bench/        # synthetic Tier 2 benchmark (build/disk/latency/RSS)
│   ├── xift-mft-spike/    # MFT scanner spike, not shipped
│   └── xift-ui-spike/     # MyGo UI spike, not shipped
├── internal/
│   ├── filter/            # 3-level pruning & dependency folding
│   ├── storage/           # columnar hot/cold storage, mmap, MemTable, WAL
│   ├── provider/          # Pure Go FS collectors (windows / darwin / linux) + 150 ms batcher
│   ├── query/             # DSL lexer/parser, sharded scanner, ranking, sessions
│   ├── ipc/               # secure local IPC & viewport RPC
│   ├── daemon/            # daemon lifecycle + `xift daemon` entry
│   ├── cli/               # CLI implementation & role dispatch
│   └── ui/                # MyGo native UI + `xift ui` entry
└── assets/icons/          # app & tray icons
```

</details>

### 🤝 Contributing

PRs are welcome! Before you open one, please make sure:

- [ ] `CGO_ENABLED=0 go build ./...` and `go test ./...` pass
- [ ] No `import "C"`. The project stays Pure Go
- [ ] Hot paths stay allocation-free (check with `-benchmem`)
- [ ] New behavior comes with tests (red → green)
- [ ] The daemon never writes to user files

---

## 🙏 Acknowledgements

- [**MyGo**](https://github.com/egoist/mygo): a native GPU UI toolkit for Go
- [**purego**](https://github.com/ebitengine/purego): calling system libraries without CGO
- [**golang.org/x/sys**](https://pkg.go.dev/golang.org/x/sys): raw syscalls on every platform
- [**Everything**](https://www.voidtools.com/), the bar we're trying to clear

## 📄 License

[Apache License 2.0](LICENSE) © Xift contributors

<div align="center">

<br/>

**If Xift saved you a few milliseconds, consider leaving a ⭐**

<sub>Built with ❤️ and an unreasonable hatred of `node_modules`.</sub>

</div>
