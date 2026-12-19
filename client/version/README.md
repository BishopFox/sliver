# client/version

## Overview

This package reads Go build metadata and compares the client version with published releases.

## Go Files

- `sliver-version.go` – Stores build metadata (version strings, commit hashes) and helper formatters.
- `updates.go` – Fetches release metadata for each enabled check and compares semantic versions. The [update command](../command/update/update.go) saves the time of the last check.
