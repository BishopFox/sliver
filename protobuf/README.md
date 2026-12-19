# protobuf

## Overview

The subpackages contain Protocol Buffer schemas and generated Go bindings. The [rpcpb](rpcpb/) package holds the gRPC service definitions and stubs.

## Go Files

- `protobufs.go` – Exposes the embedded files from `commonpb/`, `sliverpb/`, and `dnspb/` through `FS`.

## Sub-packages

- `clientpb/` – Generated client RPC message bindings. Defines client-facing request and response protobufs.
- `commonpb/` – Generated common/shared message structures. Provides utility messages reused across services.
- `dnspb/` – Generated DNS transport message bindings. Covers protobuf structures for DNS-based communications.
- `rpcpb/` – Generated RPC service definitions and gRPC stubs. Contains service interfaces and server/client scaffolding.
- `sliverpb/` – Generated core Sliver control-plane messages. Represents implant control, job, and telemetry types.
