# Core source and Mage build handoff

An installed core executor supplies source files and a Magefile bundle. The
generic workspace stage copies source bytes into a unique private directory
under the Sliver app root:

```text
slivers/<target-os>/<target-arch>/<name>/<build-id>/
  src/        copied core source
  magefiles/  the installed core's Magefile source
  inputs/     private material and build manifests
  bin/        compiler outputs and result.json
```

Copying never interprets `{{ ... }}` or any other template delimiters. A core
that requires source rendering declares an installed renderer. Sliver's
renderer runs on its staged source copy; a core without a renderer compiles
the copied files unchanged. The built-in Sliver path retains the existing
source layout, vendor dependencies, two template passes, and module/import
renaming after the copy.

The server prepares Sliver's implant mTLS, Age, and optional WireGuard
material. It writes a versioned `inputs/sliver-material.json` with owner-only
permissions. Mage receives the material file path in a private manifest;
secret values are not command-line arguments or environment variables. Only
installed and digest-pinned Magefile bundles can be executed. CoreSpec
`builder.magefile` is a relative directory within that installed executor's
bundle, not a host filesystem path.

Each Mage target accepts a manifest path as its one argument. The built-in
Sliver target uses `Build(ctx context.Context, manifestPath string) error` and
preserves the previous Go, Zig, and Garble flags and environment. Mage itself
is compiled for the server host; the manifest selects the implant target. The
server compiles a verified Magefile bundle once into a cached native runner,
then runs the target with a cancellable process and an explicit environment.
The same staged Magefile can be called with the Mage CLI. Use the
`builder.magefile` directory under the staged `magefiles/` tree:

```sh
mage -d <workspace>/magefiles/<builder.magefile> -w <workspace> build <workspace>/inputs/build.json
```

For Sliver's built-in bundle, the Magefile is directly in `magefiles/` and the
input is `inputs/go-build-....json`.

The target writes one primary output under `bin/` and publishes `bin/result.json`
after the output is complete:

```json
{"primary":"sliver.zip","displayName":"sliver.zip"}
```

The result file gives a location and display name only. The server reads the
primary output from `bin/`, checks that it is a regular file with no path
escape, validates its format and target against the frozen plan, and computes
the size and SHA-256 itself. The resulting typed bytes can be passed to the
next transform. Archives are inspected without extraction: ZIP and AR inputs
have bounded member counts and sizes, path and link checks, and ZIP CRC checks.
Installed core source and Magefiles are copied from trusted bundled
filesystems into an empty private workspace. Operator requests cannot provide
source or Magefile archives.

The RPC executor validates the core output, then applies each resolved local
transform in order. Sliver shellcode builds expose their Windows PIE, Linux
shared object, or macOS shared library as the core step; Donut, Malasada, and
Beignet each run as a separate transform. Shellcode encoders, PE metadata
spoofing, and stage framing, compression, and encryption use the same step
contract. A failed step is recorded with the prior steps' observed hashes.

Intermediate bytes live only in the executing process. Malasada's temporary
shared object and the PE metadata scratch files are private and removed after
their steps. By default, the Sliver core workspace and cryptographic material
are removed after the final artifact is saved. Each completed step records
its actual artifact type, filename, size, and SHA-256; only the final bytes
are retained in the build record and legacy Sliver storage. `regenerate`
reads the recorded final stream. Stage keys and PE donor/configuration bytes
enter through per-build inputs; the plan stores typed references, not their
contents.

For a local Sliver build, `generate --cleanup false` (or `generate beacon
--cleanup false`) keeps the exact per-build workspace after the build
completes. The command prints its server-side path under
`<server app root>/slivers/<os>/<arch>/<name>/<workspace-id>/`. Its `src/`
contains rendered source, `magefiles/` contains the Magefile, `inputs/`
contains the per-build manifest and cryptographic material, and `bin/`
contains compiler output. The workspace root also contains an executable
`build.sh` on macOS/Linux servers, or `build.ps1` on Windows servers. Run the
script from a shell with `mage` on `PATH` to rebuild the staged core using its
saved manifest. This only rebuilds the core output in `bin/`; it does not run
later transforms or update Sliver's saved build record. Sliver's Go build path
does not execute the script. This directory contains private implant keys and
must be handled like the server's other secret-bearing files. Its directories
are owner-only; the default `--cleanup true` avoids retaining this material.
`--save` still controls only the client-side binary destination. The opt-out
applies to local builds; assigned-step remote builders keep their own private
workspaces and do not support this flag. The client requires an updated
server to return the retained path; an older server still saves the binary but
reports that it did not confirm workspace retention.

Legacy direct build helpers continue to return a file path. The RPC build
path removes its private workspace after saving the output unless the caller
explicitly requests retention.

## Local native Rust CLI fixture

The Go and Rust fixtures use the same Mage runner. Go compiles the Magefile
for the host in both cases. The Go fixture reads its existing `goConfig`.
The Rust fixture reads a version 1 manifest containing `sourceDir`,
`destination`, `resultPath`, and `rustConfig`. The Rust configuration records the
absolute `cargo` and `rustc` paths, their respective `cargoVersion` and
`rustcVersion` releases, and the native `host` triple.

The test requires Cargo and rustc on the builder's `PATH` and a working
native linker. Discovery resolves rustup proxies to the installed executables.
Mage receives an explicit environment with `RUSTC` set to the selected
compiler, `RUSTUP_AUTO_INSTALL=0`, and `CARGO_NET_OFFLINE=true`. The Rust
Magefile checks both tools' releases and host triples before building the
dependency-free crate with `cargo build --frozen`.

The following command runs the offline build-pipeline suite and treats a
missing Rust installation as a failure.

```sh
SLIVER_REQUIRE_RUST_TEST=1 ./go-tests.sh --offline-build-pipeline
```

On supported hosts, the test passes the binary through artifact acceptance and
checks its name, size, and SHA-256. It runs the native CLI with `ping`, checks
for `pong`, and checks the exit status for an unknown command. A stale compiler
release or mismatched host triple must fail before publishing an artifact.
This fixture exercises the local Mage handoff.

## Installed zerg Rust core

`builtin/zerg` version 3.0.0 declares a Rust toolchain and an
executable without `goBuildMode`. Its Magefile receives a versioned
`rustConfig` with the selected Cargo and rustc paths, releases, and native
target triple. rustc must be version 1.95 or newer. It checks those tools again
before building. The Rust crate lives in `implant/zerg/source` and is embedded
through the `implant/zerg` Go package; its Magefile stays in
`server/build/core/minimal/magefiles`. The installed executor embeds a
compressed, locked Cargo
dependency archive and expands it into the private build workspace. Cargo
builds with `--frozen --release`
using the staged vendored sources. The core's mTLS cryptography is written
in Rust and compiles no C or C++ dependencies. A native linker is still needed.
The generated `config.json`
contains private implant material and is removed with the workspace.

This version changes the private build-material format. Workers advertising version
2.2.0 are rejected at registration. Previously saved profiles retain their
original core reference and require an explicit update to use 3.0.0.

The native build matrix tests compile session and beacon executables on each
advertised host. Live integration tests run Zerg against an mTLS listener and
verify operator Ping (plus basic filesystem RPCs for sessions) through local,
assigned worker, and separate process worker paths. The Rust unit tests and
built-in Go core build run in the same focused selection.

```sh
SLIVER_REQUIRE_RUST_TEST=1 ./go-tests.sh --generate-only --run 'Test(Zerg|ExecuteBuildSliverNativeExecutable|M7MinimalCore|M7RemoteMinimalCore)'
```
