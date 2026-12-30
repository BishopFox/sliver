# Go generator fork

The six files in `internal_gengo/` were copied unchanged from
[protobuf-go v1.36.12](https://github.com/protocolbuffers/protobuf-go/tree/cdd4c5f7406e82462949c7a65defa9f3029c162d/cmd/protoc-gen-go/internal_gengo).
They control the generated Go source. The generator and its upstream dependencies
are covered by the [Go Authors' license](LICENSE).

`generator.go` adapts the same release's `cmd/protoc-gen-go/main.go`. The
standalone command uses `protogen.Options.Run`. The embedded compiler calls
`Generate` directly with a serialized plugin request. Both entry points use the
same flags and callback.

The default `--go_opt=mode=upstream` uses `internal_gengo`.
`--go_opt=mode=static` selects [internal_static](internal_static), which emits
typed structs and binary codecs for [staticproto](../staticproto). The
generator reads descriptors at generation time. Static output uses numeric
tags and typed field operations. Preserve upstream protogen's exported field,
getter and oneof storage names. Optional methods yield to that API; required
codec-hook collisions are generation errors, as documented in the
[collision policy](../README.md#field-names-and-method-collisions). Codecs must
not call optional convenience methods, including setters and presence helpers.
Keep schema names and string or byte defaults
out of generated literals. The caller supplies these values as described in
the [static API guide](../README.md#static-go-messages). After changing static output,
run `./tools/update-static-types.sh` and `go test ./...` from the repository
root to regenerate the static well-known types and compatibility examples,
then check both backends against upstream.

The local module path under `google.golang.org/protobuf` lets the fork import
the original generator's internal Go packages. The repository root resolves
this module with a local `replace` directive. Keep the runtime version in both
modules aligned when rebasing the generator.

Run `go test ./...` from this directory to test the nested module.

### Consuming the compiler API

The root module uses this checkout's `generator` directory with a local
replacement. Consumers must instead specify a replacement at the same pinned
repository revision, since dependency-local replacements are ignored. For
example, when using revision `ade98bfed13a`:

```go
replace google.golang.org/protobuf/sliverarmory => github.com/sliverarmory/protoc-wasm/generator v0.0.0-20261230011324-ade98bfed13a
```

Keep this replacement aligned with `github.com/sliverarmory/protoc-wasm` and
`staticproto`. This module retains its declared `google.golang.org/protobuf`
prefix to access the upstream generator's internal implementation packages.
