# server/handlers

## Overview

RPC and event handlers that respond to client and implant requests. Routes gRPC calls to business logic modules.

## Go Files

- `beacons.go` – Handles beacon-related RPC calls and state updates.
- `handlers.go` – Registers handler functions and shared middleware.
- `pivot.go` – Processes pivot management RPCs.
- `sessions.go` – Handles session CRUD operations and telemetry routing.
- `tunnel_writer.go` – Sends tunnel responses back to clients.

### Additional source files

- `reverse_precreate.go`
