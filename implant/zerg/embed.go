// Package zerg embeds the Rust source for the minimal Sliver implant.
package zerg

import (
	"embed"
	"io/fs"
)

//go:embed all:source
var sourceFiles embed.FS

// Source returns the Rust crate as a read-only filesystem for build staging.
func Source() fs.FS {
	source, err := fs.Sub(sourceFiles, "source")
	if err != nil {
		panic(err) // The embedded directory is fixed at compile time.
	}
	return source
}
