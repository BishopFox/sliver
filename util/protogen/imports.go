package protogen

import (
	"fmt"
	"go/parser"
	"go/token"
	"strconv"
)

const (
	upstreamRuntime = "google.golang.org/protobuf/proto"
	staticRuntime   = "github.com/sliverarmory/protoc-wasm/staticproto"
)

// RewriteRuntimeImports selects the static binary API in a private workspace's
// Go source. Only the runtime import spec changes; aliases, templates, comments,
// literals, and line endings elsewhere in the input are preserved byte-for-byte.
func RewriteRuntimeImports(filename string, source []byte) ([]byte, error) {
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, filename, source, parser.ImportsOnly)
	if err != nil {
		return nil, fmt.Errorf("parse workspace imports in %s: %w", filename, err)
	}
	start, end := -1, 0
	replacement := strconv.Quote(staticRuntime)
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("read workspace import in %s: %w", filename, err)
		}
		if importPath != upstreamRuntime {
			continue
		}
		if start >= 0 {
			return nil, fmt.Errorf("duplicate protobuf runtime import in %s", filename)
		}
		start = positions.Position(imp.Path.Pos()).Offset
		end = positions.Position(imp.Path.End()).Offset
		if imp.Name == nil {
			replacement = "proto " + replacement
		}
	}
	if start < 0 {
		return source, nil
	}
	result := make([]byte, 0, len(source)+len(replacement)-(end-start))
	result = append(result, source[:start]...)
	result = append(result, replacement...)
	result = append(result, source[end:]...)
	return result, nil
}
