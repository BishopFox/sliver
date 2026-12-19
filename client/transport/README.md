# client/transport

## Overview

Client-side transports and RPC wiring to communicate with Sliver servers. Builds authenticated gRPC clients, TLS dialers, and reconnect logic. Core logic addresses mTLS within the transport package.

## Go Files

- `mtls.go` – Configures the mutual TLS gRPC transport, including dial options and credential refresh logic.

### Additional source files

- `connect_mode.go`
- `keepalive.go`
- `wireguard.go`
- `wireguard_netstack.go`
