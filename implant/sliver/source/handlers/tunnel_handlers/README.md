# implant/sliver/source/handlers/tunnel_handlers

## Overview

Specialized handlers for managing implant tunnel transports. Coordinates shell, SOCKS, port forwarding, and WASM tunnel flows.

## Go Files

- `close_handler.go` – Handles tunnel close events and resource cleanup.
- `data_handler.go` – Processes generic tunnel data frames and dispatches them to consumers.
- `portfwd_handler.go` – Deals with tunnel messages associated with port forwarding channels.
- `shell_handler.go` – Translates tunnel frames into shell IO for interactive sessions.
- `socks_handler.go` – Manages SOCKS tunnel traffic and connection tracking.
- `tunnel_writer.go` – Provides helper routines for writing frames back to the server.
- `utils.go` – Contains shared utilities used by the tunnel handlers.
- `wasm_handler.go` – Routes tunnel traffic destined for WASM-based extensions.

### Additional source files

- `shell_resize_handler_stub.go`
- `shell_resize_handler_unix.go`
