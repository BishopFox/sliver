# server/configs

## Overview

This package loads server configuration files, applies defaults, and migrates legacy settings.

## Go Files

- `ai.go` – Loads and saves provider settings in `ai.yaml`.
- `crack.go` – Defines configuration structures for cracking infrastructure.
- `database.go` – Loads and validates database connection settings.
- `http-c2.go` – Parses HTTP C2 configuration blocks.
- `http-c2_test.go` *(tests)* – Tests HTTP C2 configuration parsing logic.
- `legacy.go` – Renames legacy JSON files after migration.
- `notifications.go` – Defines notification services, templates, and event filters.
- `server.go` – Top-level server configuration loading and defaults.
- `write.go` – Writes configuration changes atomically.
