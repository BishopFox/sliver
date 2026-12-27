# client/command/builders

## Overview

Implements the 'builders' command group for the Sliver client console.

Use `builders --toolchains` to inspect the driver, target, requirements, identity
and availability in each builder's last report. The builder status and report
age show whether the builder is online and how old its observations are. A
builder with no toolchain inventory displays `unreported`.

## Go Files

- `builders.go` – Fetches external builder metadata and formats it for console display.
- `commands.go` – Registers the builders CLI command with its flags and completion helpers.
