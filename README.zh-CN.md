<div align="center">

<img src="assets/icons/xift.svg" alt="Xift logo" width="128" height="128" />

# Xift

### ⚡ 亿级文件，毫秒直达：三端统一、Pure Go、零 CGO

[English](README.md) · **简体中文**

[![CI](https://github.com/mr-dadong/Xift/actions/workflows/ci.yml/badge.svg)](https://github.com/mr-dadong/Xift/actions/workflows/ci.yml)
[![Release](https://github.com/mr-dadong/Xift/actions/workflows/release.yml/badge.svg)](https://github.com/mr-dadong/Xift/actions/workflows/release.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/mr-dadong/Xift?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![CGO](https://img.shields.io/badge/CGO__ENABLED-0-00ADD8?logo=go&logoColor=white)](#️-七大架构铁律)
[![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)](#-安装)
[![Arch](https://img.shields.io/badge/arch-amd64%20%7C%20arm64-success)](#-安装)

<br/>

<table>
<tr>
<td align="center" width="200"><h3>⚡ 3.62 ms</h3><sub>百万节点热查询</sub></td>
<td align="center" width="200"><h3>🧠 0 次分配</h3><sub>单次文件名匹配 10.24 ns</sub></td>
<td align="center" width="200"><h3>🦫 0 行 C 代码</h3><sub>Pure Go，<code>CGO_ENABLED=0</code></sub></td>
</tr>
</table>

</div>

---

## 🤔 为什么是 Xift？

Everything 在 Windows 上堪称传奇，但它只支持 Windows，全量索引常驻内存，搜索结果还会被 `node_modules` 之类的碎片淹没。Spotlight、`locate` 则不是慢、就是黑盒、要么索引过期。

**Xift 换了一条路：** 一个列式存储、`mmap` 驱动、零 GC 的搜索引擎，**从源头就拒绝收录垃圾**，三大桌面系统行为一致，并按 **1 亿+ 文件、固定内存上限、永不 OOM** 的目标设计。

<table>
<tr>
<td width="33%" valign="top">

### 🚀 快得离谱
在 16 字节、无指针的 `HotNode` 热列上做多核分片扫描；增量输入直接复用上次命中集，每次按键 **< 0.5 ms**。

</td>
<td width="33%" valign="top">

### 🧹 默认零噪声
`node_modules`、`.git`、`target`、`.venv`、浏览器缓存……在采集层直接剪枝，或**折叠成一个目录节点**。执行 `npm install` 时索引写入量为 **0**。

</td>
<td width="33%" valign="top">

### 🪶 轻如鸿毛
列式热冷分离加 `mmap`：文件大小和修改时间要等到真正渲染到屏幕上才会读进内存，索引页可以由操作系统零成本回收。

</td>
</tr>
<tr>
<td valign="top">

### 🌍 真·三端统一
Windows 用 NTFS MFT + USN Journal，macOS 用 `getattrlistbulk` + FSEvents，Linux 用 `getdents64` + `fanotify`/`inotify`，全部 **Pure Go**。

</td>
<td valign="top">

### 🔒 最小权限
守护进程对磁盘**严格只读**，所有破坏性操作都在普通权限的客户端里完成；IPC 只允许当前用户访问（DACL / `SO_PEERCRED`）。

</td>
<td valign="top">

### 🧱 永不 OOM
500 万文件以下走 `mmap` 列式扫描；超过后切换到 LSM + Trigram 倒排，外加**固定预算的 LRU 块缓存**（规划中）。磁盘里的文件越来越多，内存曲线保持平直。

</td>
</tr>
</table>

---

## 📊 性能实测

> 均在 `CGO_ENABLED=0` 下于普通桌面硬件实测，复现命令见[参与开发](#-参与开发)。

| 场景 | 实测 | 目标 |
| :--- | ---: | ---: |
| **100 万节点**热查询（多核全量扫描） | **3.62 ms** | < 10 ms |
| 增量窄化过滤（下一次按键） | **< 0.5 ms** | < 2 ms |
| 每个视口的冷列点查次数 | **1** | 仅视口 |
| ASCII 忽略大小写匹配（`BenchmarkMatchASCIIFoldZeroAlloc`） | **10.24 ns/op · 0 B/op · 0 allocs/op** | 0 分配 |
| 交叉编译矩阵（win/linux/darwin × amd64/arm64） | **6 / 6 全绿** | 6 / 6 |
| `-race` 竞态检测（storage / query / cli） | **0** | 0 |

### 🗄️ Tier 2（磁盘 LSM + Trigram）— `xift-bench` 实测

`CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 1000000 -dirs 100000 -queries 30`（Windows 11 + NVMe）：

| 指标 | 结果 |
| :--- | ---: |
| 构建 110 万节点（Dense Tier 2 段） | **2.92 s** |
| 索引磁盘占用 | **120.8 MiB** |
| 冷启动（重新打开） | **1.5 ms** |
| 选择性查询 p50 / p95 | **< 0.01 ms / 1.5 ms** |
| 宽匹配合成查询 p50 / p95 | **4.9 / 6.1 ms**（约 10 万命中、有界 Top-K 截断） |
| 查询态 RSS | **28.9 MiB**（96 MiB 缓存上限） |
| 构建峰值 RSS | **463 MiB** |

> 宽匹配数字来自刻意构造的对抗性合成语料（10% 名称共享同一词元）；Tier 2 会对宽匹配做有界 Top-K，结果标记 `truncated`。

1 亿节点（`-nodes 100000000 -dirs 10000000`，12 段，零 OOM）：

| 指标 | 结果 |
| :--- | ---: |
| 构建 1.1 亿节点（分段 + 外排） | **321 s** |
| 构建峰值 RSS | **1.67 GiB** |
| 索引磁盘占用 | **11.8 GiB** |
| 冷启动（重新打开） | **14.1 ms** |
| 宽匹配 p50 / p95（约 1000 万命中，截断） | **5.29 / 6.75 ms** |
| 窄查询 p50 / p95 | **1.54 / 4.61 ms** |
| 查询态 RSS（新进程） | **57.5 / 63.7 MiB** |

### 🎯 设计 SLA

| 维度 | Tier 1 · 约 100 万有效文件 | Tier 2 · 1 亿文件 | Everything（参照） |
| :--- | :--- | :--- | :--- |
| 引擎模式 | 列式热列 + `mmap` | LSM 分段 + Trigram + LRU | 全内存线性扫描 |
| 冷启动 | `< 0.5 s` | `< 1.0 s` | 数十秒 |
| 首字延迟 | `5–10 ms` | `5–25 ms` | 1 亿规模卡顿 |
| 变更实时可见 | `< 300 ms` | `< 300 ms` | ~100–500 ms |
| 守护进程内存 | **~35–65 MB** | **硬上限，如 128 MB** | ~240 MB / 6–10 GB |
| 待机 / 编译风暴 CPU | `~0.0%` / `< 0.5%` | `~0.0%` / `< 3%` | 高频刷库 |

---

## 🏗️ 架构全景

```mermaid
flowchart TD
    subgraph Clients["🧑 客户端（普通用户权限）"]
        UI["MyGo 原生 GPU UI"]
        CLI["xift 命令行"]
        MCP["MCP Server / 本地 API"]
    end

    subgraph IPC["🔐 本地安全 IPC"]
        Pipe["Named Pipe + DACL / Unix Socket + SO_PEERCRED"]
    end

    subgraph Daemon["⚙️ xift daemon（磁盘只读）"]
        Query["DSL 解析 → 多核分片扫描 → 排序"]
        Storage["MemTable + mmap 热列 (hot.col · names.col)"]
        Cold["冷列：sizes.col · mtimes.col"]
        Batcher["150 ms 微批次聚合与抵消"]
        Pruner["三级剪枝器 (PrunedDirSet, O(1))"]
        Providers["Pure Go 采集器：MFT/USN · FSEvents · fanotify"]
    end

    UI --> Pipe
    CLI --> Pipe
    MCP --> Pipe
    Pipe --> Query
    Query --> Storage
    Query -. "仅视口行" .-> Cold
    Providers --> Pruner --> Batcher --> Storage
```

### 🧬 16 字节的心脏

```go
// HotNode：16 字节、零指针、noscan，GC 完全不会扫描它
type HotNode struct {
    NameOff   uint32 // 在 names.col 中的偏移
    ParentIdx uint32 // 父目录 NodeID
    NameLen   uint16 // 文件名 UTF-8 长度
    Flags     uint16 // IsDir | Deleted | Hidden | Folded | System | ...
    ExtID     uint16 // 扩展名驻留 ID → ext: 过滤 O(1)
    VolID     uint16 // 所属卷 ID
}
```

移动一个含 **50 万子文件**的目录，只需改写 **1 个 `uint32`**；在 Tier 2 中删除一个文件，只需翻转 **1 个 bit**。

### 🗄️ Tier 2 存储（≥ 500 万有效节点）

有效节点超过 500 万（或低内存模式）后，新段切换到 Tier 2 布局：trigram/bigram 倒排旁挂文件（拼音首字母单独命名空间）、Front Coding 名称块，且**所有读取只走块缓存**——不再整文件 `mmap`，常驻内存由 96 MiB 分片 LRU 缓存（默认值，可配置）硬性封顶，与索引规模无关。实时变更只写 MemTable 与墓碑位；低优先级后台 worker 负责把 Tier 1 段重建为 Tier 2，并在段数超过 8 时合并最旧段。fuzzy（乱序子序列）仅保留在 Tier 1：trigram posting 无法在不全扫的前提下覆盖它。

构建期内存同样有界：`BuildBudgetBytes`（默认 2 GiB）约束单段构建状态，名字按 fold 排序外排为 run、倒排 posting 超预算时按 gram 外排并在完成阶段归并；单卷节点超过 `DenseSegmentNodes`（默认 1000 万）会自动拆分为多段提交，累计段数超过 32 或总字节超过 4 GiB 才触发分层合并。

Tier 2 交互查询采用**有界 Top-K**：默认最多验证 8192 条命中（`SearchOptions.CandidateBudget`），命中数更多时结果标记 `Truncated`，`Total` 退化为已确认命中的下界；需要精确总数时调用不受预算限制的 `Engine.Count`（可能更慢）。Tier 1 段仍在内存/`mmap` 列上完整扫描，语义不变。

### 🌪️ 抗风暴事件流水线

```mermaid
flowchart LR
    OS["内核事件"] --> Gate{"PrunedDirSet<br/>O(1) 闸门"}
    Gate -- "位于 node_modules 内" --> Drop1["🗑️ 丢弃：0 锁、0 分配"]
    Gate -- "放行" --> Ring["RingBuffer 65536"]
    Ring --> Win["150 ms 窗口"]
    Win -- "Create → Modify → Delete" --> Drop2["🗑️ 直接抵消"]
    Win -- "N × Modify" --> One["合并为 1 × ModifyMeta"]
    Win -- "积压 > 80%" --> Rescan["有界 RescanDir"]
    One --> Mem["MemTable（< 300 ms 可见）"]
```

> `npm install` 一口气写入 8 万个文件，最终只产生 **1** 条索引记录（顶层 `node_modules` 目录本身），其余 79,999 个事件都在闸门处被拦下。

---

## 🛡️ 七大架构铁律

| # | 铁律 | 带来什么 |
| :-: | :--- | :--- |
| 1 | **双进程权限解耦** | Daemon 只读磁盘，破坏性操作由普通权限 UI 执行 |
| 2 | **源头剪枝与依赖折叠** | `HardExclude` / `Fold` / `SoftDemote` 三级治理，O(1) 拦截 |
| 3 | **列式热冷分离** | 文件名常驻热列，大小和时间留在磁盘 |
| 4 | **自适应双模存储** | 500 万以下走 `mmap`，以上走 LSM + Trigram + LRU，永不 OOM |
| 5 | **零 GC 堆区** | 热路径全部使用扁平、无指针（`noscan`）结构 |
| 6 | **内核推送 + 150 ms 抵消** | 不轮询扫盘，瞬时文件风暴在窗口内自行抵消 |
| 7 | **视口虚拟化 & 零 CGO** | 客户端只拉取可见的 50~100 行；禁止 `import "C"` |

---

## 📦 安装

### 预编译二进制

从 [**Releases**](https://github.com/mr-dadong/Xift/releases) 下载对应平台的压缩包，每个资产都附带 `.sha256`，另有汇总的 `checksums.txt`。

| 系统 | amd64 | arm64 | 安装包 |
| :--- | :-: | :-: | :--- |
| 🪟 Windows | ✅ `.zip` | ✅ `.zip` | 免安装 |
| 🍎 macOS | ✅ `.zip` | ✅ `.zip` | 免安装 |
| 🐧 Linux | ✅ `.tar.gz` | ✅ `.tar.gz` | `.deb` · `.rpm` |

每个压缩包与 Linux 安装包都只含一个程序 `xift`，它承载三种角色：CLI 检索、常驻 daemon（`xift daemon`）与 MyGo 桌面 UI（`xift ui`，也是零参默认行为）。

| 调用方式 | 用途 |
| :--- | :--- |
| `xift` | 启动桌面 UI 托盘宿主（双击默认行为） |
| `xift daemon` | 常驻索引，接收内核实时文件事件 |
| `xift index` / `xift search` / `xift mcp` | 命令行索引、检索与 MCP Server |

> **从 v0.1.0 升级**：`xift-daemon` 与 `xift-ui` 独立可执行文件已不再提供，请改用 `xift daemon` 与 `xift ui`（不保留过渡别名）。

零参启动已开箱即用：托盘宿主会收养已运行的 daemon，若端点空闲则自动拉起 `xift daemon`；全新数据目录会在后台建立首份索引。`xift status --daemon` 可查看进度（`scanning`、`indexed_nodes`、`current_volume`），首扫期间检索照常应答、命中随扫描增长。

查看当前构建版本（无需索引或运行中的 daemon）：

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

### 从源码安装

```bash
go install github.com/mr-dadong/Xift/cmd/xift@latest
```

源码构建未注入发布元数据，版本显示为 `0.2.1-dev`；只有预编译产物携带正式版本号。

完全不需要 C 工具链。

---

## 🚀 快速上手

```bash
# 1. 桌面 UI：双击可执行文件，或零参数启动。
#    首次运行由托盘宿主拉起 daemon 并在后台建立索引。
xift                    # 托盘宿主 + 全局热键 + 托管 daemon

# 2. 搜索（首扫进行中结果会随扫描逐步增多）
xift report 2026 ext:pdf,docx !draft

# 3. 查看索引统计、推荐存储档位与首扫进度
xift status
xift status --daemon    # 含 scanning/done、indexed_nodes、current_volume

# 4. 仍保留纯 CLI 建索引（daemon 运行期间请勿执行）
xift index ~
xift ""                 # 逃生口：显式执行一次空查询检索
```

### 🔎 查询 DSL 速查表

| 查询 | 含义 |
| :--- | :--- |
| `report 2026` | 空格即 **AND** |
| `"*.go \| *.rs"` | `\|` 即 **OR**，支持通配符 `*` `?` |
| `ext:pdf,docx` | 扩展名集合，O(1) `ExtID` 比对 |
| `size:>50mb dm:7d` | 大小 / 修改时间过滤（只对候选集点查冷列） |
| `path:src/engine` | 匹配完整路径 |
| `!node_modules !draft` | 排除 |
| `(a \| b) c` | 分组 |
| `type:file` / `type:dir` | 节点类型 |
| `in:node_modules lodash` | 按需**深入**被折叠的依赖目录检索，不污染常驻索引 |
| `all:kernel32` / `sys:` | 解除系统文件降权 |
| `content:"mutex"` | L2 正文过滤（仅白名单目录），与其余条件 **AND** 求交 |

### 📝 L2 正文检索与离线卷快照

L1 只索引文件名与元数据。可按目录显式加入 L2 白名单，为 UTF-8 文本/代码建立独立的正文索引
（单文件 ≤ 4 MiB，trigram 倒排 + 精确子串校验）：

```bash
xift l2 add ~/code          # 加入白名单；daemon 在线时立即扫描并建索引
xift l2 status --json       # 白名单、已索引数、跳过计数、磁盘占用/上限、暂停标记
xift l2 remove ~/code
xift 'content:"mutex" ext:go'   # 正文条件与所有 L1 条件 AND 求交
```

- `content:` 只返回文件级结果，不含行号、片段或正文高亮。
- 被折叠/排除的路径（`node_modules`、`.git`、构建产物）与 L1 一样直接跳过。
- 变更在 60 秒内可见（3 秒防抖）；建索引期间不阻塞任何 L1 查询。
- 需以 `xift daemon --l2` 显式启用（默认关闭；未启用时不读取任何白名单目录）。默认开启实时监听时，白名单内的变更在 60 秒内进入正文索引。
- 启动时只对**索引无法续接**的卷做白名单校验（可续接的卷靠停机期间事件回放收敛），且这次校验是增量的：已索引且路径与修改时间都未变的文件直接跳过、不读正文，跳过数在 `xift l2 status` 里显示为 `unchanged`。同一文档重新索引会退役上一份，命中数不会随重启次数增长。
- 正文索引的实时更新不依赖事件源是否自带路径：即使内核事件只提供父节点标识与文件名（Windows USN Journal），daemon 也会在写入索引前解析出路径，创建、修改、删除与重命名同样生效。
- 实时监听在事件积压过半时会降级为目录级重扫；重扫失败不会推进该卷游标，错误经 `xift status --daemon --json` 的 `watch.volumes[].last_error` 报告。`--watch=false` 时索引保持启动时的静态状态。
- 重启能否追上停机期间的变更，取决于内核提供了什么。具备变更日志的卷（提权下的 Windows NTFS、macOS FSEvents）会从持久化位置继续并回放停机期间的事件；其余场合（Linux 全平台、Windows 非提权）内核没有可回溯历史，daemon 会把该卷报告为 `stale`（`watch.volumes[].stale_reason` 为 `no_journal`、`unclean_shutdown` 或 `unknown_previous_run`），并在后台重建，而不是宣称它是最新的。重建是边扫边并入索引的，扫描结束后才移除磁盘上已不存在的条目，因此重建期间该卷已有结果一直可搜索，不会出现整卷空窗。
- 首次索引由 daemon 自身的 L1 扫描完成，不再需要宿主注入路径解析器。
- 旧版本写下的索引在打开时会改名为 `l2.v1.bak` 并按新格式重建。
- 未配置白名单或 L2 未启用时，`content:` 查询返回空结果并附带明确 warning，绝不静默忽略条件。
- 资源上限：L2 独立块缓存 16 MiB（不计入 L1），正文索引磁盘上限 4 GiB（达到后暂停写入），单文件 4 MiB。

卷快照把某个卷的条目物化为可移植的只读副本，拔盘后仍可检索：

```bash
xift snapshot export --volume 1 --out D:\snap-vol1 --label backups
xift snapshot import D:\snap-vol1
xift snapshot list --json
xift snapshot remove 1
```

包内 `snapshot.json` 记录卷标识/卷标/根路径/导出时间/节点数与每个文件的 crc32c；
损坏或不完整的包在挂载前即被拒绝。挂载后的条目参与普通查询，结果行标注
`snapshot_vol` 与 `offline: true`，且永不参与压缩、墓碑清理或写入。

daemon 会订阅每个卷的内核变更日志，按 150ms 微批次合并写入，名称变更远低于
300ms 即可见。每个卷的游标持久化并在重启后继续追赶；若日志已回绕，该卷会在后台
重建，期间查询保持可用。暂不检测卷热插拔，新卷需重启 daemon 后生效。

### 🤖 AI Agent：MCP Server 与 Go SDK

本地 AI Agent 可通过 Model Context Protocol 服务直接检索 daemon 索引；Go 程序可通过
类型化 SDK 调用同一套能力。

```bash
# stdio：由客户端把服务作为子进程拉起
xift mcp --transport stdio

# 本地 HTTP：同一回环端口同时提供旧版 SSE 与 Streamable HTTP
xift mcp --transport http --addr 127.0.0.1:7331
```

仅接受 `127.0.0.1`、`::1` 与 `localhost`；携带非回环 `Origin` 的请求直接返回 `403`。

| 端点 | 传输 |
| :--- | :--- |
| `POST /mcp`、`DELETE /mcp` | Streamable HTTP（会话标识经 `Mcp-Session-Id` 传递；`GET /mcp` 返回 `405`） |
| `GET /sse`、`POST /message?sessionId=…` | 旧版 SSE |

服务暴露三个工具：

| 工具 | 参数 | 返回 |
| :--- | :--- | :--- |
| `search_files` | `query`（必填）、`limit` 1–100、`offset`、`sort`、`desc` | 路径、名称、`is_dir`、大小、修改时间、得分 |
| `search_content` | `query`（必填，至少 3 个字符）、`limit` 1–50、`context_lines` 0–5 | 路径、命中行号与片段 |
| `get_recent_files` | `limit` 1–100、`days` 1–3650、可选 `path` 前缀 | 按修改时间倒序的文件行 |

`search_content` 依赖 daemon 的 L2 索引：以 `xift daemon --l2` 启动，并用
`xift l2 add <dir>` 加入白名单。片段由原文件读取（单文件最多 1 MiB、5 处命中），
因此运行 MCP 的进程需能读取命中文件。daemon 未运行时服务仍可启动，工具调用会返回
带端点信息的错误。

Claude Code 接入示例：

```bash
claude mcp add xift -- xift mcp --transport stdio
```

Go SDK：

```go
import (
    "context"

    "github.com/mr-dadong/Xift/pkg/sdk"
)

client, err := sdk.Dial(ctx, sdk.Options{}) // 空端点 = 当前用户默认端点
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

`SearchFiles` 会自动按视口翻页。由于 daemon 每条连接只允许一个活动会话，同一客户端的
查询调用会串行执行；`Status` 等无状态调用仍可并行。

### 🖥️ 桌面 UI（`xift ui`）

双击可执行文件（零参数）或以显式角色启动即可。托盘宿主现在负责本地 daemon 生命周期：先探测端点，已运行的 `xift daemon` 直接收养，否则自动拉起（默认数据目录，Windows 下无控制台窗口）。全新索引会在后台建立，首扫期间窗口以「正在建立索引 · 已索引 N 项」替代连接错误横幅，完成后自动重放当前查询。终端启动保留控制台，双击启动不产生任何控制台或终端窗口。

```bash
# 1. 双击 xift 或零参数启动：托盘宿主 + 主窗口 + 托管 daemon + 后台首扫
xift

# 2. 可选：自行启动 daemon（托盘宿主会收养，不重复拉起）
xift daemon             # 默认开启实时监听；--watch=false 使用静态索引
                        # --first-scan=false 关闭自动首扫

# 3. 桌面搜索 UI 角色
xift ui                 # 显式角色，打开主窗口
xift ui -mode tray      # 常驻托盘，不打开窗口
xift ui -mode tray      # 仅驻留系统托盘，按需唤起
```

| 快捷键 | 操作 |
| :--- | :--- |
| `Ctrl+Alt+Space` | 全局唤起 / 聚焦主窗口（可在设置页修改） |

快捷键保存在数据目录的 `settings.json`，可在窗口内「设置」按钮中修改，改完立即生效。
| `↑` / `↓` | 在可浏览结果范围内上下选择 |
| `Enter` | 使用系统默认应用打开所选文件（同步更新 Frecency 排序权重） |
| `Ctrl+Enter` | 在系统文件管理器中定位所选文件目录（同步更新 Frecency 排序权重） |
| `Tab` | 开关右侧非阻塞内置预览（文本/代码/Markdown、图片缩略图、`.zip`/`.tar.gz` 目录头、PDF 元信息） |
| `右键` | 弹出原生右键菜单（打开、定位目录、复制路径/文件名、开关预览、折叠所属目录、永久排除此路径） |
| `拖拽` | 将结果行直接拖出到外部编辑器、聊天软件或文件管理器 |
| `Esc` | 隐藏窗口到托盘（连续全隐藏满 30 秒后窗口渲染子进程自动退出，彻底归还 GPU 与显卡驱动内存，零 GPU 托盘宿主保持常驻） |

**平台要求与说明：**
- **Windows**：使用系统全局热键与通知区域托盘。若快捷键被其他软件占用，窗口会明确提示冲突绑定，托盘入口保持可用。
- **macOS**：使用菜单栏托盘与系统全局快捷键。如遇系统权限限制或快捷键冲突，窗口提示条会明确展示受影响的绑定。
- **Linux（X11 / Wayland）**：X11 下直接注册热键；Wayland 下通过 `xdg-desktop-portal` GlobalShortcuts 请求授权，用户拒绝或改键后状态提示会同步更新。托盘使用 StatusNotifierItem，无托盘宿主时自动降级保留窗口入口。

### 🧰 Unix 管道友好

```bash
xift ext:log "size:>100mb" -0 | xargs -0 rm -i        # NUL 分隔路径
xift "*.go" path:internal --count                    # 只要数量
xift dm:1d --jsonl | jq -r '.path'                   # 流式 JSON 行
xift ext:mp4 --sort size --desc --limit 10           # 最大的 10 个视频
xift --daemon ext:go --limit 50                      # 通过 IPC 查询运行中的守护进程
```

<details>
<summary><b>全部搜索参数</b></summary>

```text
--data-dir <dir>    索引数据目录（默认：$XIFT_DATA_DIR 或用户缓存目录）
--daemon            通过本地安全 IPC 查询运行中的 xift daemon（不回退本地）
--endpoint <addr>   覆盖 Daemon IPC 端点（配合 --daemon）
--json              输出结构化 JSON
--jsonl             输出逐行 JSON（每行一条）
-0, --zero          以 NUL 字节分隔路径（配合 xargs -0）
-c, --count         仅输出匹配总数
--limit <n>         最大返回条数（默认 100）
--offset <n>        分页偏移（默认 0）
--sort <field>      排序：relevance | name | size | mtime（默认 relevance）
--desc              降序（用于 name/size/mtime）
--sep <char>        路径分隔符（默认系统原生）
```

</details>

---

## 🗺️ 路线图

| 阶段 | 范围 | 状态 |
| :--- | :--- | :-: |
| **0 · 技术 Spike** | MyGo `ui.List` 300 万行压测 · Pure Go MFT 扫描与两阶段剪枝 | ✅ |
| **1 · Tier 1 引擎** | 列式存储 + `mmap` + MemTable + WAL · 三级剪枝 · 三端采集器 · 150 ms 批处理 · 查询 DSL · CLI | ✅ |
| **2 · 原生 UI** | 安全 IPC 与视口分页 RPC · 单一主窗口 · 模糊 / 拼音 / Frecency · 图标图集 · 原生右键与拖拽 · 内置预览 | ✅ |
| **3 · 亿级与生态** | Tier 2 LSM + Trigram + 固定预算 LRU · 白名单目录全文 · 离线卷快照 · MCP Server | 🔭 |

---

## 🧑‍💻 参与开发

```bash
git clone https://github.com/mr-dadong/Xift.git && cd Xift

# 启用提交身份白名单钩子（用旧式 noreply 或无关邮箱会被拒绝）
git config core.hooksPath .githooks

# 针对当前主机构建：Windows 产物为 GUI 子系统（见下方说明）
make dist
make check-subsystem   # 若 dist/xift.exe 退回控制台子系统则失败

# 单元测试（始终零 CGO）
CGO_ENABLED=0 go test ./...

# 竞态检测（仅竞态检测器本身需要 CGO）
CGO_ENABLED=1 go test -race -count=1 ./internal/...

# 基准测试
CGO_ENABLED=0 go test -run '^$' -bench . -benchmem ./internal/query/...

# Tier 2 端到端合成压测（构建 / 磁盘 / 冷启动 / 延迟 / RSS）
CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 1000000 -dirs 100000 -queries 30
CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 100000000 -dirs 10000000 -queries 50
#   其他参数：-data-dir <dir> -keep -tier2=false -cache-bytes <n> -terms 'a|b' -json
```

### Windows：产物为带资源段的 GUI 子系统二进制

Windows 产物同时携带图标与版本信息。Xift 用普通 `go build` 构建，因此由
`cmd/xift-winres` 从 `assets/icons/xift.ico` 生成 `.syso` 资源对象，Go 链接器会自动
从 main 包吸收它；该工具在任意宿主机（含 Linux 发布 runner）上运行，不新增依赖。

### Windows：产物为 GUI 子系统二进制

单一 `xift` 二进制同时承载桌面 UI 角色，因此 Windows 构建链一律链接 `-H=windowsgui`。控制台子系统产物会让每次双击都弹出终端窗口——无论默认终端是 `conhost` 还是 Windows Terminal（ConPTY）。CLI 角色在运行期补偿：除非启动方是桌面 shell 或父进程已注入管道，否则附加父控制台（`AttachConsole(ATTACH_PARENT_PROCESS)`），从而保留终端可见输出、管道与重定向。

平台说明：PowerShell 不会把 GUI 子系统进程自身写入的内容重定向到文件（`xift --version > out.txt` 得到空文件），而 `cmd.exe` 与 POSIX shell 可以。这是 PowerShell 对 GUI 子系统子进程的既有行为，Xift 无法改变；此类命令请改用 `| Out-File` 或在 `cmd` 中执行。

<details>
<summary><b>目录结构</b></summary>

```text
Xift/
├── cmd/
│   ├── xift/              # 单一产品二进制：CLI + `daemon` + `ui` 三角色
│   ├── xift-bench/        # Tier 2 合成压测（构建/磁盘/延迟/RSS）
│   ├── xift-mft-spike/    # MFT 扫描探针，不随发布
│   └── xift-ui-spike/     # MyGo UI 探针，不随发布
├── internal/
│   ├── filter/            # 三级剪枝与依赖折叠
│   ├── storage/           # 列式热冷存储、mmap、MemTable、WAL
│   ├── provider/          # Pure Go 三端采集器 + 150 ms 批处理
│   ├── query/             # DSL 解析、分片扫描、排序、会话
│   ├── ipc/               # 本地安全 IPC 与视口 RPC
│   ├── daemon/            # 守护进程生命周期 + `xift daemon` 入口
│   ├── cli/               # 命令行实现与角色分发
│   └── ui/                # MyGo 原生 UI + `xift ui` 入口
└── assets/icons/          # 应用与托盘图标
```

</details>

### 🤝 贡献指南

欢迎提 PR！提交前请确认：

- [ ] `CGO_ENABLED=0 go build ./...` 与 `go test ./...` 通过
- [ ] 没有 `import "C"`，项目始终保持 Pure Go
- [ ] 热路径保持零分配（用 `-benchmem` 验证）
- [ ] 新行为附带测试（先红后绿）
- [ ] 守护进程绝不写入用户文件

---

## 🙏 致谢

- [**MyGo**](https://github.com/egoist/mygo)：Go 原生 GPU UI 工具包
- [**purego**](https://github.com/ebitengine/purego)：无需 CGO 调用系统库
- [**golang.org/x/sys**](https://pkg.go.dev/golang.org/x/sys)：全平台底层系统调用
- [**Everything**](https://www.voidtools.com/)，我们努力超越的标杆

## 📄 许可证

[Apache License 2.0](LICENSE) © Xift contributors

<div align="center">

<br/>

**如果 Xift 帮你省下了几毫秒，欢迎点个 ⭐**

<sub>用 ❤️ 和对 `node_modules` 毫无道理的憎恨打造。</sub>

</div>
