# protobuf

## Overview

The subpackages contain Protocol Buffer schemas and generated Go bindings. The [rpcpb](rpcpb/) package holds the gRPC service definitions and stubs.

## Generation

`make pb` maintains upstream bindings for the repository, server, clients and
gRPC. Keep these packages on the upstream protobuf runtime.

Go implant builds generate a separate set of bindings inside their private
source workspace with protoc-wasm's static backend. The builder generates
`commonpb` and `sliverpb` together, and `dnspb` when DNS is enabled, from the
same canonical schemas. Generation precedes source rendering and import
relocation. Generated bindings and the pinned static runtime are included in
retained workspaces and exported source archives so they can rebuild offline.
The compiler and generator run only on the builder.

Tracked implant source and repository tests use the upstream protobuf API and
field names. Workspace staging rewrites only the protobuf runtime import specs
in its private source copy to select protoc-wasm's static binary API. Retained
workspaces need no runtime adapter or extra build tag. Schema and generator
provenance is written to `inputs/protobuf-generation.json` in the build workspace.

See [the generator dependency notes](../util/protogen/README.md) before updating
the pinned compiler, generator or runtime.

## Go Files

- `protobufs.go` – Exposes the embedded files from `commonpb/`, `sliverpb/`, and `dnspb/` through `FS`.

## Sub-packages

- `clientpb/` – Generated client RPC message bindings. Defines client-facing request and response protobufs.
- `commonpb/` – Generated common/shared message structures. Provides utility messages reused across services.
- `dnspb/` – Generated DNS transport message bindings. Covers protobuf structures for DNS-based communications.
- `rpcpb/` – Generated RPC service definitions and gRPC stubs. Contains service interfaces and server/client scaffolding.
- `sliverpb/` – Generated core Sliver control-plane messages. Represents implant control, job, and telemetry types.
