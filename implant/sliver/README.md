# Sliver implant

This package embeds the Go implant source and its pinned Go module dependencies for server-side builds. The runtime implementation lives in [`source/`](source/); `implant.go` exposes the embedded source, module files, and vendor tree to the build system. `scripts/` maintains the vendored dependency snapshot.

The Go compiler builds a private, rendered copy of `source/` for each implant. The repository copy remains unchanged.
