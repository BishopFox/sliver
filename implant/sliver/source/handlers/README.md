# implant/sliver/source/handlers

## Overview

Runtime message handlers that react to server instructions. Dispatches inbound RPC messages to feature-specific executors, including native and WASM extension lifecycle requests.

## Go Files

- `extensions-wasm.go` – Routes extension-related RPC messages to the WASM runtime.
- `handlers_extensions.go` – Shared Windows, macOS, and Linux native extension registration, invocation, and listing handlers.
- `handlers-wireguard.go` – Handles WireGuard control messages and state updates.
- `handlers.go` – Registers core handler functions and shared dispatch utilities.
- `handlers_darwin.go` – macOS-specific handler bindings and feature toggles.
- `handlers_generic.go` – Generic handler implementations used when no platform specialization is required.
- `handlers_linux.go` – Linux-focused handler logic and build tags.
- `handlers_unix.go` – Shared macOS and Linux permission-change handlers.
- `handlers_windows.go` – Windows-specific handler implementations.
- `kill-handlers.go` – Processes kill commands for sessions and tasks in a platform-agnostic way.
- `kill-handlers_windows.go` – Windows-specific kill command handling.
- `pivot-handlers.go` – Manages pivot-related messages and tunnel setup instructions.
- `rpc-handlers-cgo.go` – CGO-enabled RPC handler variants for platforms that require it.
- `rpc-handlers-generic.go` – Generic RPC handler implementations shared across builds.
- `rpc-handlers.go` – Core RPC handler registration and dispatch loop.
- `rpc-handlers_darwin.go` – macOS-specific RPC handler tweaks.
- `rpc-handlers_linux.go` – Linux RPC handler customizations.
- `rpc-handlers_windows.go` – Windows RPC handler customizations.
- `tun-rportfwd.go` – Handles tunnel messages specific to reverse port forwarding channels.
- `tun.go` – Processes generic tunnel control messages and orchestrates link state.

### Additional source files

- `execute_children.go`
- `handlers_bof.go`

## Sub-packages

- `matcher/` – Matcher logic for routing inbound messages to the right handlers. Builds lookup tables and rule evaluations for message dispatch.
- `tunnel_handlers/` – Specialized handlers for managing implant tunnel transports. Coordinates shell, SOCKS, port forwarding, and WASM tunnel flows.
