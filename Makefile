# Xift — developer entry points.
#
# Every target mirrors the authoritative commands from CI
# (.github/workflows/ci.yml), the release pipeline
# (.github/workflows/release.yml), and the README development section.
# The project stays Pure Go: all targets pin CGO_ENABLED=0, except `race`,
# which needs CGO for the detector itself only (same carve-out as the CI
# race job). CGO_ENABLED=0 remains the shipped-product gate everywhere.

# Windows (native cmd/PowerShell): recipes are POSIX sh, but a stock
# Windows PATH carries no sh.exe (Git for Windows only adds Git\cmd), so
# mingw32 make falls back to cmd.exe for recipes and $(shell ...), and
# every target breaks. Point SHELL at Git's sh.exe explicitly and prepend
# Git's bin dirs to the make process PATH so both recipes and $(shell)
# find sh, git, date, grep, awk alike. The 8.3 short name dodges the space
# in "Program Files": make splits a spaced SHELL value on whitespace and
# treats "C:/Program" as the shell. Probe the common layouts (Git for
# Windows 64/32-bit, MSYS2); when none match, stay silent and keep the
# stock behavior (POSIX hosts, Git Bash, CI runners already expose sh).
ifeq ($(OS),Windows_NT)
SH := $(firstword $(wildcard \
	C:/PROGRA~1/Git/usr/bin/sh.exe \
	C:/PROGRA~2/Git/usr/bin/sh.exe \
	C:/msys64/usr/bin/sh.exe))
ifneq ($(SH),)
SHELL := $(SH)
GITROOT := $(patsubst %/usr/bin/sh.exe,%,$(SH))
export PATH := $(PATH);$(GITROOT)/usr/bin;$(GITROOT)/mingw64/bin;$(GITROOT)/cmd
endif
endif

BIN      := xift
PKG      := github.com/mr-dadong/Xift
DIST     := dist
DESCRIBE := $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.2.0-dev)
VERSION ?= $(patsubst v%,%,$(DESCRIBE))
COMMIT  := $(shell git rev-parse --short=7 HEAD 2>/dev/null || echo none)
DATE    := $(shell date -u '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || echo unknown)
LDFLAGS := -s -w \
	-X $(PKG)/internal/version.Version=$(VERSION) \
	-X $(PKG)/internal/version.Commit=$(COMMIT) \
	-X $(PKG)/internal/version.BuildDate=$(DATE)

# Windows resources (icon, version tab) live in a .syso the Go linker picks up
# from the main package. Xift builds with plain `go build`, so the object is
# generated on demand instead of relying on `mygo build`.
RSRC_AMD64 := cmd/$(BIN)/rsrc_windows_amd64.syso
RSRC_ARM64 := cmd/$(BIN)/rsrc_windows_arm64.syso

# Host binary suffix (release matrix appends .exe per GOOS instead).
ifeq ($(OS),Windows_NT)
EXE := .exe
# The single xift binary also carries the desktop UI role, so Windows artifacts
# must be GUI-subsystem: a console-subsystem image makes every double-click open
# a terminal window (conhost, or Windows Terminal with ConPTY as default).
# The CLI role reattaches to the parent console at runtime, which keeps terminal
# output, pipes and redirection working without a console-subsystem image.
GUI_LDFLAGS := -H=windowsgui
else
EXE :=
GUI_LDFLAGS :=
endif

.DEFAULT_GOAL := help
.PHONY: help resources build dist release test race bench bench1m fmt fmt-check vet lint smoke check-subsystem clean

help: ## Print this target list
	@grep -E '^[a-zA-Z0-9_-]+:.*##' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*##"}; {printf "  %-12s %s\n", $$1, $$2}'

resources: ## Generate the Windows .syso resources (icon, version tab)
	CGO_ENABLED=0 go run ./cmd/xift-winres -arch amd64 -version $(VERSION) -out $(RSRC_AMD64)

build: resources ## Compile all packages, then link the host binary into dist/ (zero CGO)
	CGO_ENABLED=0 go build ./...
	@mkdir -p $(DIST)
	CGO_ENABLED=0 go build -ldflags "$(GUI_LDFLAGS)" -o $(DIST)/$(BIN)$(EXE) ./cmd/$(BIN)

dist: resources ## Build the release-style binary for the host platform into dist/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS) $(GUI_LDFLAGS)" -o $(DIST)/$(BIN)$(EXE) ./cmd/$(BIN)

release: ## Cross-compile the six release-platform binaries into dist/
	mkdir -p $(DIST)
	for goos in windows linux darwin; do \
		for goarch in amd64 arm64; do \
			ext=""; \
			gui=""; \
			if [ "$$goos" = "windows" ]; then \
				ext=".exe"; gui="-H=windowsgui"; \
				CGO_ENABLED=0 go run ./cmd/xift-winres -arch $$goarch -version $(VERSION) \
					-out cmd/$(BIN)/rsrc_windows_$$goarch.syso || exit 1; \
			fi; \
			echo "GOOS=$$goos GOARCH=$$goarch -> $(DIST)/$(BIN)_$${goos}_$${goarch}$$ext"; \
			CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch \
				go build -trimpath -ldflags "$(LDFLAGS) $$gui" -o "$(DIST)/$(BIN)_$${goos}_$${goarch}$$ext" ./cmd/$(BIN) || exit 1; \
		done; \
	done

check-subsystem: ## Fail if the Windows artifact is not a GUI-subsystem PE (drift gate)
	CGO_ENABLED=0 go run ./cmd/xift-pecheck -file $(DIST)/$(BIN)$(EXE) -want gui

# Package selector for test/race; defaults to the whole module (CI parity).
# Scope a run with e.g. `make test PKGS=./internal/query/...`
PKGS ?= ./...

test: ## Run all tests (zero CGO; 30m wall clock matches the control-plane gate)
	CGO_ENABLED=0 go test -count=1 -timeout 30m $(PKGS)

race: ## Run all tests under the race detector (CGO for the detector only)
	go test -race -count=1 -timeout 30m $(PKGS)

bench: ## Benchmark the query hot paths
	CGO_ENABLED=0 go test -run '^$$' -bench . -benchmem ./internal/query/...

bench1m: ## Synthetic 1M-node Tier 2 benchmark (build/disk/cold start/latency/RSS)
	CGO_ENABLED=0 go run ./cmd/xift-bench -nodes 1000000 -dirs 100000 -queries 30

fmt: ## Rewrite formatting in place
	gofmt -w .

fmt-check: ## Fail if any file is not gofmt-clean (CI lint gate)
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Files need gofmt:"; echo "$$unformatted"; exit 1; \
	fi

vet: ## Static analysis (zero CGO)
	CGO_ENABLED=0 go vet ./...

lint: fmt-check vet ## gofmt gate + go vet (CI lint leg)

smoke: dist ## Verify the injected build identity of dist/xift
	./$(DIST)/$(BIN)$(EXE) --version | grep -F "xift version "

clean: ## Remove build artifacts
	rm -rf $(DIST)
	rm -f $(RSRC_AMD64) $(RSRC_ARM64)
