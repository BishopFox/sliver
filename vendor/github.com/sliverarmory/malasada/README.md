# malasada

[Donut](https://github.com/sliverarmory/wasm-donut) for Linux, converts a Linux ELF shared object (`.so`) into a position-independent `.bin` blob that can be executed directly from memory (for example, by copying it into an `mmap`'d region and jumping to it as a function pointer).

This project intentionally avoids `memfd` (`memfd_create`, `execveat` on memfd, etc).

## Supported Platforms

- Linux `amd64`
- Linux `arm64`
- Linux `386`

## Build

Requirements:

- Go 1.25.6+
- Zig 0.17.1 (pinned in `.zig-version`; required for `go generate` and cross-architecture unit tests)

Build the CLI:

```bash
make
```

## Quick Start (Local)

Build a hello-world `.so`, convert it to a `.bin`, and run it with the included runner:

```bash
# Build payload .so
go build -buildmode=c-shared -o /tmp/hello.so ./testdata/hello

# Convert .so -> .bin (call the exported symbol "Hello")
./malasada --call-export Hello -o /tmp/hello.bin /tmp/hello.so

# Optional: compress the embedded payload (stage0 will depack before loading)
./malasada --compress --call-export Hello -o /tmp/hello.compressed.bin /tmp/hello.so

# Build the runner (PIC shellcode executor) with zig cc
zig cc -O2 -o /tmp/runner ./testdata/runner/runner.c

# Run it (stage0 hands off to ld-linux; runner will not return)
/tmp/runner /tmp/hello.bin
```

Expected output contains:

```
hello from go
```

## go generate (Prebuild + Embed stage0)

The repo embeds prebuilt `stage0` blobs:

- `internal/stage0/stage0_linux_amd64.bin`
- `internal/stage0/stage0_linux_arm64.bin`
- `internal/stage0/stage0_linux_386.bin`

Install the pinned compiler on Linux or macOS (amd64/arm64):

```bash
bash scripts/install-zig.sh /tmp/malasada-zig
export PATH="/tmp/malasada-zig:$PATH"
```

The installer verifies the official archive against `scripts/zig-sha256.txt`.
`go generate` rejects a Zig version that differs from `.zig-version`.
If you edit `internal/stage0/stage0.c` or `internal/stage0/linker.ld`, regenerate them:

```bash
go generate ./...
```

The CLI always uses the embedded `stage0` blobs; no Zig is needed to build the
CLI or at runtime. Commit regenerated blobs alongside source changes.

CI generates all three blobs once on Linux amd64, records their SHA-256 hashes
and source/compiler provenance, and uploads one `stage0-bins` artifact. Both
the language and Sliver e2e suites download and verify those exact bytes.
The release workflow invokes the same validation workflow, then embeds the
same artifact in every platform's CLI. Publication requires both complete e2e
matrices and every CLI build to pass. Releases include the stage0 blobs,
provenance, and checksums. Test and release jobs never regenerate their own
copies.

## Docker Test Harness

The [end-to-end workflow](.github/workflows/e2e.yml) runs on every pull request and
push to `main`, and can also be started manually. It tests Linux `amd64`, `arm64`,
and `386`. Each architecture runs the Go unit tests and executes three shared
libraries through the real CLI and in-memory runner, both uncompressed and
compressed: 18 payload executions across the matrix.

- C checks a constructor and basic arithmetic.
- Rust and Go each fetch `https://example.com/` with certificate validation and
  require HTTP 200. Redirects, request errors, and other status codes fail.

Each execution must exit successfully and print its expected success marker.
Crashes, missing output, and timeouts fail the test. Internet access and working
DNS are required for the HTTP checks; outages are reported as test failures.

`testdata/Dockerfile` pins the Go and Rust toolchains and builds native payloads
and the C runner. Local builds regenerate stage0 with the shared Zig 0.17.1 pin.
CI sets `STAGE0_SOURCE=stage0-artifact` to consume the downloaded blobs and their
checksum manifest without regenerating. CI uses native amd64/arm64 runners and
an i386 container on amd64 for 32-bit coverage.
The image build is cacheable, but tests run in a fresh container every time.
No local Go, Rust, or Zig installation is needed for these Docker tests.

Examples:

```bash
make docker-test E2E_ARCH=amd64
make docker-test E2E_ARCH=arm64
make docker-test-386

# Equivalent commands (select a matching platform for both):
docker buildx build --load --platform linux/amd64 --target e2e \
  -t malasada-e2e:amd64 -f testdata/Dockerfile .
docker run --rm --platform linux/amd64 -e MALASADA_TEST_ARCH=amd64 malasada-e2e:amd64
```

Cross-architecture local execution requires Docker emulation support (included
in Docker Desktop). The default Docker build target, `test`, also runs the
suite during the build; use the commands above to ensure execution is never
skipped because of Docker's build cache.

## Sliver End-to-End Matrix

The reusable [Sliver workflow](.github/workflows/sliver-e2e.yml) is called by the
[end-to-end workflow](.github/workflows/e2e.yml) on pull requests, pushes to
`main`, manual runs, and release validation. It executes natively on Linux
`amd64` and `arm64` using a pinned Sliver source revision. Each job verifies the
shared stage0 artifact, builds the current malasada CLI, and starts an isolated
Sliver server with listeners bound to loopback.

Each architecture covers all 12 combinations of:

| Dimension | Values |
|---|---|
| Transport | mTLS, WireGuard, HTTP |
| Implant mode | Session, beacon |
| Compression | None, aPLib (`--compress`) |

That is 24 cases across Linux `amd64` and `arm64`. Sliver generates shared
libraries exporting `StartW`; the current malasada CLI converts them into
uncompressed and compressed blobs for execution through the C runner. Sliver's
shellcode encoders are not part of this matrix.

Every case must register from the expected runner PID, operating system,
architecture, and transport, then return the exact nonce from Sliver's `ping`
RPC. Beacon cases wait for the completed task response; queuing a task does not
pass the test. Connection timeouts, runner crashes, and failed pings fail the
case. The driver continues through the remaining cases and exits unsuccessfully
if any case fails. CI publishes a Markdown coverage summary and retains JSON
coverage plus per-case logs, including failed cases.

To run locally on a matching Linux host, install GCC, make, the pinned Zig 0.17.1, and the Go
version required by Sliver's `go.mod`. Internet access is required to download
Sliver's build assets and Go dependencies. Use a separate, clean Sliver checkout:

```bash
git clone https://github.com/BishopFox/sliver.git .cache/sliver
git -C .cache/sliver checkout 9c722840c7a5c792f0376434d2f2cc01313a9e3d
make stage0
SLIVER_DIR="$PWD/.cache/sliver" MALASADA_TEST_ARCH=amd64 \
  bash testdata/sliver/run.sh
```

Use `MALASADA_TEST_ARCH=arm64` on an arm64 host. For a focused local run, append
filters such as `-transports http -implant-modes beacon` to the script command;
both compression settings still run. CI uses the complete matrix.

The script runs the harness unit tests and builds the driver against Sliver's
vendored dependencies without adding them to malasada's Go module. Server
state, credentials, payloads, and executables use temporary directories and are
removed when the test finishes. Logs and coverage reports default to
`testdata/sliver/results`; override that location with `SLIVER_E2E_LOG_DIR`.
