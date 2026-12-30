# Build-workspace protobuf generation

`protogen.Generate` compiles canonical `.proto` schemas into a private build
workspace using protoc-wasm's published Go API. Its schema filesystem is
read-only, and generated output is written only to the workspace. The
repository's ordinary protobuf packages retain upstream bindings.

The compiler, generator and `staticproto` runtime are pinned together at commit
`e74b5b257e9752d185eddeba602e1a1aaabb392c`:

- Compiler/runtime: `v0.1.1-0.20261230023043-e74b5b257e97`
- Nested generator: `v0.0.0-20261230023043-e74b5b257e97`

The generator retains the module path `google.golang.org/protobuf/sliverarmory`
to access upstream generator internals. The root `go.mod` supplies a versioned
replacement to `github.com/sliverarmory/protoc-wasm/generator` at the same
commit. No dependency requires a local checkout or a source patch.

Update both dependency pins and `SourceRevision` together. Regenerate the root
vendor tree with the standard command:

```sh
go mod vendor
```

The implant has independent module inputs in `implant/sliver/go-mod`,
`implant/sliver/go-sum` and `implant/sliver/vendor/`. Keep its runtime pin and
vendored static runtime synchronized with the builder. The compiler and
generator stay on the builder; only generated bindings and the static runtime
are needed to rebuild a retained implant workspace offline.
