# protoc-wasm

Generate Go code with one executable. The `protoc` command embeds the C++ Protocol Buffers
compiler built for WASI, its standard import files, and a local fork of `protoc-gen-go`.
It runs the compiler with [wazero](https://github.com/tetratelabs/wazero) and calls
the Go generator in process. No C++ runtime, separate WebAssembly runtime, or plugin
installation is required for Go generation.

## Use

Download the archive for your OS and architecture and `SHA256SUMS` from
[GitHub Releases](https://github.com/sliverarmory/protoc-wasm/releases).
After verifying the checksum, extract the archive. Run the included command by
path to keep it separate from an existing installation.

```sh
mkdir -p generated
./protoc -I cmd/protoc/testdata --go_out=generated \
  --go_opt=paths=source_relative address.proto book.proto
```

The example uses the schemas in this checkout. For your own schemas, use their
import directory after `-I`. Set `option go_package` in the schema or supply
the usual `--go_opt=Mfile.proto=example.org/project/pkg` mapping. The default
generator (`mode=upstream`) uses the standard `google.golang.org/protobuf` runtime.

The archive also includes a standalone `protoc-gen-go` executable. You can use
it with a native compiler or override the built-in generator explicitly.

```sh
./protoc --plugin=protoc-gen-go=/path/to/protoc-gen-go \
  --go_out=. --go_opt=paths=source_relative example.proto
```

Other plugins, including `protoc-gen-go-grpc`, run as native processes from
`PATH` or a supplied `--plugin` path. Use trusted plugins and command lines.
The compiler has the caller's normal filesystem access. This CLI uses WASI for
portability and does not isolate untrusted workloads. Wazero caches compiled
code in the user's cache directory under `protoc-wasm` when writable.

On Windows, use `protoc.exe`. Use forward slashes in response files. Normal
command-line drive paths are translated to WASI paths. UNC paths are unsupported.

### Static Go messages

Use `--go_opt=mode=static` with either the embedded compiler or this project's
standalone Go plugin for a smaller binary in applications that exchange binary
protobuf messages. Generate all application schemas and their dependencies in
the same mode. Keep the two versions in separate output directories.

```sh
mkdir -p generated
./protoc -I cmd/protoc/testdata/compat --go_out=generated \
  --go_opt=mode=static --go_opt=paths=source_relative \
  legacy.proto record.proto route.proto batch.proto
```

Use the [staticproto](staticproto) package from the same revision as the generator.
For local development from another module, add
`replace github.com/sliverarmory/protoc-wasm => /path/to/protoc-wasm`
to its `go.mod` and run `go mod tidy` after generation.

```go
import (
    compat "example.org/check/generated" // Use your module's import path.
    proto "github.com/sliverarmory/protoc-wasm/staticproto"
)

func roundTrip(src *compat.Batch) (*compat.Batch, error) {
    data, err := proto.Marshal(src)
    if err != nil {
        return nil, err
    }
    dst := new(compat.Batch)
    return dst, proto.Unmarshal(data, dst)
}
```

Static code uses numeric field tags and [local wire helpers](staticproto/wire).
It has no serialized file descriptors, reflection or global type registry.
Static `.pb.go` files contain no nonempty string literals outside imports and
no nonempty byte literals. Go identifiers and source comments remain visible.
Regenerate **all** static packages together when upgrading the runtime.

#### Caller-supplied defaults and names

* Set explicit proto2 or Editions string and bytes defaults in the declaring
  package once at startup, before concurrent use. For example, set
  `compat.Default_Legacy_Label = label` from application configuration.
  Unconfigured defaults are empty strings or nil bytes. Getters copy byte
  defaults. Defaults never set field presence. Numeric defaults are generated.
* Enum `String()` returns a decimal number. Required-field errors identify
  fields by number. `proto.MessageName(m)` returns an empty string unless the
  application defines a `StaticName() string` method on the type.
* Any, Duration, Empty, FieldMask, Struct, Timestamp and wrappers use
  [static well-known types](staticproto/types/known). Pack an Any with
  `anypb.New(typeURL, src)` and unpack it with `a.UnmarshalTo(expectedURL, dst)`.
  This checks the final URL segment. The application must associate the
  expected name or URL with the correct Go destination type.

#### Binary operations

* Messages have typed accessors, presence checks, `Size`, `Marshal`,
  `MarshalAppend` and `Unmarshal`. The package also provides `Equal`, `Clone`,
  `CloneOf`, `Merge`, `Reset` and `CheckInitialized`. Access unrecognized wire
  fields with `ProtoUnknown` and `ProtoSetUnknown`. The `GetUnknown` and
  `SetUnknown` aliases remain available when the schema permits.
* Use `proto.MarshalOptions{Deterministic: true}` for reproducible ordering.
  Unmarshal resets the destination and preserves unknown fields by default.
  `proto.UnmarshalOptions` supports `Merge`, `DiscardUnknown` and `RecursionLimit`.
  Both option types support `AllowPartial` to defer required-field checks.
* `MarshalTo` and `UnmarshalFrom` use length-prefixed frames. The default read
  limit is 4 MiB. Set `UnmarshalOptions.MaxSize` in bytes or use `-1` to
  disable the limit for trusted input.
* Proto2 extensions use typed keys. `proto.ReadExtension(m, E_Trace)` returns
  a validated snapshot. `proto.GetExtension` allows partial messages.
  Use `proto.SetExtension` to save changes.
  `proto.RangeExtensions(m, visit)` visits populated keys in field-number order.
  Keys generated together in the same Go package are automatic. Supply other
  keys in the `Extensions` slice of both option types and after `visit` when
  enumerating. Without a key, its wire data is treated as unknown.

Static messages cannot be passed to APIs requiring the standard
`proto.Message`, such as `protojson` or the default gRPC protobuf codec.
Use the default generator for those APIs, descriptor options and MessageSet.

## Go API

The `compiler` package exposes the same embedded compiler without spawning a
process or changing the application's working directory. For schema files in an
`fs.FS`, use a self-contained generation request:

```go
err := compiler.Generate(ctx, compiler.GenerateOptions{
    Sources:   os.DirFS("schemas"),
    Files:     []string{"address.proto", "book.proto"},
    OutputDir: outputDir, // An existing output directory.
    Mode:      "upstream", // Or "static" for a complete static dependency graph.
    Stderr:    diagnostics,
})
```

`Generate` mounts schemas read-only and permits only the built-in Go generator.
Each invocation owns its WASI runtime and plugin state, supports context
cancellation, and can run concurrently with separate output directories. Set
`CacheDir` to reuse compiled WebAssembly; generation also works without a cache.

Use `compiler.Run(ctx, args, compiler.Options{WorkingDir: dir, ...})` for ordinary
protoc command arguments and native plugins. Like the CLI, this lower-level API
has the caller's normal filesystem and native plugin access. Streams and the
working directory are explicit and do not mutate process-global state.

The compiler and static runtime must use the same pinned revision. When
consuming the unpublished nested generator module directly, the top-level
consumer must supply the versioned module replacement documented in the
[generator module](generator/README.md); dependency-local replacements do not
propagate into consuming modules.

## Develop

Use Go 1.25 or newer. The checked-in WebAssembly module and imports allow a
normal Go build from a clean checkout. Both commands support `CGO_ENABLED=0`.

```sh
mkdir -p bin
go build -o bin/ ./cmd/...
go test ./...
(cd generator && go test ./...)
```

The default Go generator lives in [generator/internal_gengo](generator/internal_gengo)
and the static generator in [generator/internal_static](generator/internal_static).
The [generator module](generator/README.md) shares its implementation between
the built-in generator and the executable. Keep the root and nested modules
together when building. The root module resolves the local fork with `replace`.

For byte comparisons against upstream, set `NATIVE_PROTOC` and `UPSTREAM_GEN_GO`
to absolute paths to the reference compiler and plugin and run
`go test -count=1 -v ./cmd/protoc`. CI also compiles and round-trips messages
from the generated Go package and checks diagnostics and plugin selection.

### TCP compatibility with upstream Go code

`go test ./...` includes a two-way loopback test. To run it alone, use

```sh
go test -count=1 -v -run '^TestTCPCompatibility$' ./cmd/protoc
```

One process uses [checked-in upstream Go code](cmd/protoc/testdata/compat).
The other uses Go code freshly generated in each mode by this checkout's
embedded compiler. Each side sends length-delimited messages over TCP and
checks decoded fields against independently constructed values. A separate
exchange uses static messages on both ends.

The import chain runs from `batch.proto` through `route.proto` and `record.proto`
to `legacy.proto`. It spans Edition 2024, proto3 and proto2. The tests cover
recursive route branches, nested oneofs, integer-keyed maps, proto2 defaults
and extensions, and packed and unpacked samples. Each receiver also unpacks a
`Route.Segment.Stop` from `google.protobuf.Any` and compares it with the stop
in the route. An older reader changes the sequence number and forwards the
message. The newer reader checks that every other field survived.

No native tools are needed for the test. To refresh the reference after a
schema change, run `./tools/update-compat.sh` and review the `.pb.go` diff.
To change upstream versions, edit the pins at the top of
[the script](tools/update-compat.sh) first. Update the Linux archive SHA-256
when changing the compiler version. The script
installs the pinned upstream Go plugin in `.build/`. On Linux x86-64 it
downloads and verifies the compiler. On other hosts, supply the pinned
native `protoc` on `PATH` or set `NATIVE_PROTOC` to its absolute path.

CI runs the exchange and size comparison on Linux, macOS and Windows for
pushes to main, pull requests and release tags. Linux regenerates the reference
files, [static examples](cmd/protoc/testdata/static) and static well-known
types and fails on drift. Run `./tools/update-static-types.sh` to refresh both
sets of static files. The separate byte comparison checks the default generator
against upstream, including version headers. Update the pins alongside the
embedded toolchain.

`TestStaticRegressions` compiles the [regression schemas](cmd/protoc/testdata/regressions)
with both backends. It exercises public imports, name collisions, extension
validation, defaults, message operations and deterministic encoding. It uses
the pinned native tools when both environment variables above are set and
the embedded upstream generator otherwise. `TestStaticOutput` checks generated
source and runtime dependencies.

### Compare compiled sizes

```sh
go test -count=1 -v -run '^TestStaticBinarySize$' ./cmd/protoc
```

This builds each consumer with both runtimes using `CGO_ENABLED=0`, `-trimpath`,
`-buildvcs=false` and `-ldflags="-s -w"`. The [wire consumer](cmd/protoc/testdata/size/main.go)
forwards an upstream Batch through an older schema and updates its sequence
number. The [operations consumer](cmd/protoc/testdata/size/operations/main.go)
also clones, resets, merges, compares, validates and encodes deterministically.
Upstream verifies both results, including exact bytes for deterministic output.
The test requires smaller static executables with no dependency on `reflect`
or the upstream protobuf runtime. Savings depend on the reachable types and
other packages linked by the application.

### Rebuild WebAssembly

Run `./wasm/build.sh` on Linux or macOS with Bash, curl, tar, patch, shasum,
CMake 3.20+ and Ninja. Set `JOBS` to control parallelism (default 4). The
script verifies the archives before unpacking them in `.build/`. It downloads
WASI SDK 29.0 unless you provide `WASI_SDK_PREFIX` pointing to that SDK.
Commit the regenerated `compiler/protoc.wasm` and `compiler/include/` with
source changes. The Rebuild WebAssembly workflow builds from source on demand
and on PRs that change these inputs, tests the result and uploads the module.

The compiler fork is maintained as [a small patch](wasm/wasi.patch) and a
[replacement for POSIX subprocess handling](wasm/subprocess.cc). The upstream
compiler still owns parsing, descriptor handling and writing output. The host
handles plugin calls using serialized `CodeGeneratorRequest` and
`CodeGeneratorResponse` messages. The single-threaded WASI build uses upb's
non-exception WebAssembly mode and disables zlib.

## Releases

CI runs on Linux, macOS and Windows for pushes to main and pull requests.
Pushing a version tag such as `v0.1.0` reruns the tests, cross-compiles the
commands and publishes a GitHub Release only after all jobs and checksums pass.
Pre-release tags produce GitHub prereleases. The build covers macOS, Windows,
Linux, DragonFly BSD, FreeBSD, NetBSD, OpenBSD, illumos and Solaris.
32-bit ARM builds require ARMv7. Run these commands from the repository root
to inspect the complete target list or build a subset into an empty directory.

```sh
go run ./tools/release -list
go run ./tools/release -version v0.1.0 -targets linux/amd64,windows/arm64 -out dist
```

## Sources and notices

- [protobuf v37.1](https://github.com/protocolbuffers/protobuf/tree/cd9ea386b0feb3983d4e9ea59bd5c07bd36f8183), including standard imports, upb and utf8_range
- [protobuf-go v1.36.12](https://github.com/protocolbuffers/protobuf-go/tree/cdd4c5f7406e82462949c7a65defa9f3029c162d/cmd/protoc-gen-go)
- [Abseil 20250814.1](https://github.com/abseil/abseil-cpp/tree/d38452e1ee03523a208362186fd42248ff2609f6) and [WASI SDK 29.0](https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-29)
- [Aperture Robotics' single-threaded WASI stubs](https://github.com/aperturerobotics/protobuf/blob/47cced4c3e9a13f1f73c7ab5d8319c109b0d279d/src/google/protobuf/compiler/wasi_stubs.cc), adapted in `wasm/wasi_stubs.cc`
- [wazero v1.12.0](https://github.com/tetratelabs/wazero/tree/v1.12.0)

See [LICENSE](LICENSE), [generator/LICENSE](generator/LICENSE) and [licenses](licenses).
