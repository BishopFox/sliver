// Package protogen prepares the protobuf bindings used by a private Go build
// workspace. The repository's own generated bindings remain upstream bindings.
package protogen

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	protobufs "github.com/bishopfox/sliver/protobuf"
	"github.com/sliverarmory/protoc-wasm/compiler"
)

// SourceRevision pins the compiler, generator and static runtime together.
const SourceRevision = "de0639bb956269c8791533a5266b88737cf4df05"

// Identity binds builder identity and retained build inputs to the published
// compiler, generator and runtime revision.
func Identity() string { return "protoc-wasm/" + SourceRevision + "/static" }

// Generate writes a complete, consistently static schema dependency closure
// beneath sourceDir. It never writes to the canonical protobuf source tree.
func Generate(ctx context.Context, sourceDir string, includeDNS bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	output := filepath.Join(sourceDir, "protobuf")
	if err := os.MkdirAll(output, 0700); err != nil {
		return fmt.Errorf("create protobuf output directory: %w", err)
	}
	files := []string{"commonpb/common.proto", "sliverpb/sliver.proto"}
	if includeDNS {
		files = append(files, "dnspb/dns.proto")
	}
	var diagnostics bytes.Buffer
	cacheDir := ""
	if userCache, err := os.UserCacheDir(); err == nil {
		cacheDir = filepath.Join(userCache, "sliver", "protoc-wasm")
	}
	if err := compiler.Generate(ctx, compiler.GenerateOptions{
		Sources:   protobufs.FS,
		Files:     files,
		OutputDir: output,
		Mode:      "static",
		CacheDir:  cacheDir,
		Stderr:    &diagnostics,
	}); err != nil {
		return fmt.Errorf("generate workspace protobuf bindings: %w: %s", err, diagnostics.String())
	}
	return nil
}
