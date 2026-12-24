# malasada

malasada converts a Linux ELF shared object (`.so`) into a position-independent `.bin` blob executed directly from memory. It is "Donut for Linux" and intentionally avoids `memfd`/`execveat` and writing to disk. The CLI itself runs on Linux, macOS, and Windows, but the payloads it generates only target Linux amd64/arm64/386.

## Commands

```bash
make            # build CLI (cross-compile friendly: forces CGO_ENABLED=0)
make test       # go test ./...
make stage0     # go generate ./... — regenerate embedded stage0 blobs (needs pinned Zig 0.17.1)
make docker-test-386  # end-to-end test in a linux/386 container
```

- Building and testing require the three embedded `internal/stage0/stage0_linux_*.bin` blobs to exist; `make build`/`make test` fail with "Run: make stage0" if missing. `go generate ./...` (pinned Zig required) regenerates them from `internal/stage0/stage0.c` + `linker.ld`.
- Zig is only needed for `go generate`, Docker e2e tests, and building the test runner — not for building or unit-testing the CLI.

## Architecture

- `malasada.go` (root package): the entire library. `ConvertSharedObject()` is the entry point: parses the ELF (hand-rolled 32/64-bit ELF parsing, not `debug/elf` for mutation), patches the `.so` so its ELF entry calls a chosen exported symbol (default `StartW`), extracts `.init_array` vaddrs, assembles an arch-specific entry stub with Keystone (go-keystone), and concatenates stage0 + payload.
- `cli/main.go`: thin cobra wrapper. Output defaults to `<input>.bin`; `--call-export`, `--compress` (alias `--compression`).
- `internal/stage0/`: C PIC loader blob compiled with `zig cc` and embedded via `go:embed`. `genstage0/main.go` is the generator run by `go generate` (directive lives in `malasada.go`).
- `internal/aplib/`: pure-Go aPLib compressor (Go code in the package root: `pack.go`, `depack.go`, `safe.go`). The `internal/aplib/aplib/` subdirectory is the vendored original aPLib C source/docs — do not confuse the two.
- `testdata/`: `hello/` test payload, `runner/runner.c` (executor for e2e), `Dockerfile` (e2e harness), and `SUBSTANTIAL_INDUSTRY.so` (amd64-only real-world test payload).

## Testing

- Standard Go tests. Architecture-dependent tests use build tags (`//go:build linux`, e.g. `compress_linux_test.go`, `malasada_test.go`) and shell out to `go build -buildmode=c-shared` + `gcc`, so they need CGO-enabled Go and gcc, and skip if absent.
- `stub_golden_test.go` pins exact assembled stub bytes — if you change stub generation, the golden hex must be regenerated deliberately, not edited to pass.
- Language-payload e2e runs in Docker: `docker buildx build --platform linux/amd64 -f testdata/Dockerfile .` (also arm64, 386). Note the Dockerfile sets `CGO_ENABLED=1`, unlike the Makefile.
- Sliver e2e runs natively on Linux amd64/arm64 via `testdata/sliver/run.sh` and the separate `sliver-e2e.yml` workflow. Each architecture covers mTLS/WireGuard/HTTP × session/beacon × none/aPLib compression: 12 cases per architecture, without Sliver's encoder axis. It builds against a clean, pinned Sliver checkout, converts generated shared libraries with the current malasada CLI, and requires registration plus an exact Ping nonce reply, including completed beacon task responses. Failed cases remain failures while the rest of the matrix runs; JSON/Markdown coverage and per-case logs are retained. See README for prerequisites and local commands; Sliver dependencies stay outside malasada's Go module.
- The `SUBSTANTIAL_INDUSTRY` e2e payload never returns; its test treats timeout (exit 124/137) as success.

## Gotchas

- Embedded stage0 bytes may be read-only; `buildStage0` always copies before mutating — keep that pattern.
- The Makefile forces `CGO_ENABLED=0` for reliable cross-compiles; don't add cgo dependencies to the CLI.
- `.zig-version` and `scripts/zig-sha256.txt` pin Zig and its official archive checksums; `scripts/install-zig.sh` installs it on Linux/macOS. The generator rejects other versions.
- `e2e.yml` generates stage0 once via `stage0.yml` on Linux amd64, then both reusable e2e suites consume that checksum-verified artifact. Release calls this same validation workflow, builds every CLI from that artifact, and publishes only after both e2e suites and all builds pass. Local Docker tests regenerate by default; `STAGE0_SOURCE=stage0-artifact` requires supplied blobs and `SHA256SUMS`.
- Payload length is patched into stage0 (`patchStage0PayloadLen`); compression wraps the `.so` payload in aPLib that stage0 depacks before loading.
- Loader behavior in stage0 (`internal/stage0/stage0.c`): all loader failures exit with the single code 127; the resident msda header + payload bytes are wiped on every exit path (success and failure); auxv is obtained by scanning the host's initial kernel-built stack (mincore probing up to the stack top, then scanning down for a well-formed auxv) rather than reading `/proc/self/auxv` — AT_SECURE is forced to 0 so a setuid host cannot trigger glibc's rtld scrubbing. Known limitation: payload segments mapped `PF_W|PF_X` stay RWX in `/proc/pid/maps` (Go c-shared payloads have one); a full W^X split would require payload cooperation and is a documented follow-up.
