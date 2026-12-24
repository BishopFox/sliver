GO ?= go
ZIG ?= zig
ZIG_VERSION := $(shell cat .zig-version)

BIN ?= beignet
RUNNER_BIN ?= testdata/runner/runner

GO_CACHE_DIR ?= $(CURDIR)/.go-cache
ZIG_CACHE_DIR ?= $(CURDIR)/.zig-cache

export GOCACHE := $(GO_CACHE_DIR)
export ZIG_GLOBAL_CACHE_DIR := $(ZIG_CACHE_DIR)
export ZIG_LOCAL_CACHE_DIR := $(ZIG_CACHE_DIR)

.PHONY: all check-zig generate test runner clean

all: $(BIN)

check-zig:
	@test "$$($(ZIG) version)" = "$(ZIG_VERSION)" || { \
		echo "Zig $(ZIG_VERSION) is required (see .zig-version)" >&2; exit 1; \
	}

generate: check-zig
	$(GO) run ./internal/tools/genstager -src internal/loader/beignet_loader.c -out internal/stager -zig "$(ZIG)"

test: check-zig
	$(GO) test ./...

$(GO_CACHE_DIR):
	@mkdir -p $@

$(ZIG_CACHE_DIR):
	@mkdir -p $@

$(BIN): $(GO_CACHE_DIR)
	$(GO) build -o $@ ./cli

runner: $(RUNNER_BIN)

$(RUNNER_BIN): testdata/runner/runner.c .zig-version $(ZIG_CACHE_DIR) | check-zig
	$(ZIG) cc -target aarch64-macos -o $@ $<

clean:
	rm -f $(BIN) $(RUNNER_BIN)
	rm -f runner payload.bin
	rm -rf $(GO_CACHE_DIR) $(ZIG_CACHE_DIR)

