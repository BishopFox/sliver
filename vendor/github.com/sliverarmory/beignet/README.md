# Beignet

[Donut](https://github.com/sliverarmory/wasm-donut) for MacOS, converts `darwin/arm64` and `darwin/amd64` `.dylib` files into MacOS PIC shellcode, can be used as a CLI or imported as a golang library.

### CLI

Convert a dylib to a raw shellcode buffer:

`./beignet --out payload.bin ./payload.dylib`

Optionally compress the staged dylib with aPLib (AP32):

`./beignet --compress --out payload.bin ./payload.dylib`

Optionally load the module without registering it in dyld's image list
(arm64 dyld4 path only; `_dyld_image_count` and friends will not report it.
Objective-C and Swift runtime behavior that depends on image load
notifications may be affected):

`./beignet --skip-dyld-registration --out payload.bin ./payload.dylib`

### Compile from Source

`make`

### Regenerating the embedded loader (darwin/arm64 + darwin/amd64)

Install the Zig release in [`.zig-version`](.zig-version) (currently 0.17.1), then
run `make generate`. This regenerates both architectures. `make test` and
`make runner` check the same Zig version; CI and release builds use the shared
Zig setup action. `go generate ./internal/stager` remains available when managing
the compiler yourself.

### Dylib end-to-end tests

The [macOS Dylib E2E workflow](.github/workflows/dylib-e2e.yml) runs independently
of Sliver on pushes to `main` and pull requests targeting `main`. It regenerates
both loaders and runs the existing shellcode execution tests natively on macOS
26/27 arm64 and macOS 15 amd64, with raw and aPLib-compressed payloads. These
tests use the Go dylib in `testdata/dylib` on arm64, the C marker bundle on amd64,
and the Foundation dylib in `testdata/objc` on both architectures. Each case must
execute successfully and write the expected marker file. CI uploads the test log
for each runner.

Run the existing dylib execution tests locally on macOS:

```sh
make generate
GOCACHE="$PWD/.go-cache" go test -count=1 -v -run '^TestDylibToShellcode_' .
```

### Sliver end-to-end tests

The separate [macOS Sliver E2E workflow](.github/workflows/sliver-e2e.yml) runs on
pull requests targeting `main` and pushes to `main`. Native macOS 26/27 arm64 and
macOS 15 amd64 jobs each test uncompressed and aPLib-compressed shellcode, for six execution
cases. The arm64 jobs additionally exercise the `--skip-dyld-registration` loading
mode in both compression modes (four more cases). The macOS 27 job uses GitHub's [`xcode-27` image](https://github.com/actions/runner-images/blob/main/images/macos/xcode-27-arm64-Readme.md). Every
case generates a Sliver dylib, converts it with the Beignet CLI built from this
checkout, executes it, waits for the matching mTLS session (including PID,
architecture, and transport), and checks an exact `ping` nonce round trip.

Run locally on macOS with Go 1.27.5, Xcode command line tools, and the pinned Zig:

```sh
make generate
make test
./scripts/test-sliver-e2e.sh
# Reuse an existing Sliver checkout as a read-only source for the pinned commit:
./scripts/test-sliver-e2e.sh ../sliver
# On Apple Silicon with Rosetta installed, also execute the amd64 cases:
TARGET_ARCH=amd64 ./scripts/test-sliver-e2e.sh ../sliver
```

The script snapshots the commit in `testdata/sliver/revision` into a temporary
directory and adds a focused test to Sliver's existing E2E harness. The original
Sliver checkout is never changed. Sliver's shared-library generation works for
both architectures; conversion uses the current Beignet CLI, so Sliver's vendored
Beignet cannot mask a regression. The pinned Sliver compiler assets also use
Zig 0.17.1, and the script checks that this matches `.zig-version`.

`COMPRESSION=raw` or `COMPRESSION=aplib` selects one case; the default is both.
Logs and binary hashes are saved under `.e2e/results-<arch>-<compression>`
(`RESULTS_DIR` overrides this). Public compiler downloads are cached in
`.e2e/assets`; temporary server state and payloads are removed at shutdown.
CI uploads only the result logs. Both unit and E2E failures fail the workflow.

The arm64 loader selects dyld's interfaces by their available symbols. It
supports the legacy `MachOFile`/`withVMLayout` interface and macOS 27's
`UnsafeHeader`/`std::span` interface, without relying on the layout of dyld's
private `JustInTimeLoader` class.
Image notifications precede initializers, and both run on the regular stack so
Objective-C registration and initializer calls back into `dlopen` work. The
unit suite includes a Foundation dylib with a reentrant `+load` method to cover
this sequence with both compression options.
