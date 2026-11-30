# Xift — developer entry points.
#
# Every target mirrors the authoritative commands from CI
# (.github/workflows/ci.yml), the release pipeline
# (.github/workflows/release.yml), and the README development section.
# The project stays Pure Go: all targets pin CGO_ENABLED=0, except `race`,
# which needs CGO for the detector itself only (same carve-out as the CI
# race job). CGO_ENABLED=0 remains the shipped-product gate everywhere.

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

# Host binary suffix (release matrix appends .exe per GOOS instead).
ifeq ($(OS),Windows_NT)
EXE := .exe
else
EXE :=
endif

.DEFAULT_GOAL := help
.PHONY: help build dist release test race bench bench1m fmt fmt-check vet lint smoke clean

help: ## Print this target list
	@grep -E '^[a-zA-Z0-9_-]+:.*##' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*##"}; {printf "  %-12s %s\n", $$1, $$2}'

build: ## Compile all packages, then link the host binary into dist/ (zero CGO)
	CGO_ENABLED=0 go build ./...
	@mkdir -p $(DIST)
	CGO_ENABLED=0 go build -o $(DIST)/$(BIN)$(EXE) ./cmd/$(BIN)

dist: ## Build the release-style binary for the host platform into dist/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BIN)$(EXE) ./cmd/$(BIN)

release: ## Cross-compile the six release-platform binaries into dist/
	mkdir -p $(DIST)
	for goos in windows linux darwin; do \
		for goarch in amd64 arm64; do \
			ext=""; \
			if [ "$$goos" = "windows" ]; then ext=".exe"; fi; \
			echo "GOOS=$$goos GOARCH=$$goarch -> $(DIST)/$(BIN)_$${goos}_$${goarch}$$ext"; \
			CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch \
				go build -trimpath -ldflags "$(LDFLAGS)" -o "$(DIST)/$(BIN)_$${goos}_$${goarch}$$ext" ./cmd/$(BIN) || exit 1; \
		done; \
	done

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
