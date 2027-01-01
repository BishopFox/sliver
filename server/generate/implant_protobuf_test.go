package generate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	implant "github.com/bishopfox/sliver/implant/sliver"
	protobufs "github.com/bishopfox/sliver/protobuf"
	"github.com/bishopfox/sliver/server/build/core/workspace"
	"github.com/bishopfox/sliver/util/protogen"
)

func TestSliverCoreAdapterSourceCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := renderSliverGoCode(ctx, "", nil, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled source generation: %v", err)
	}
}

func TestSliverCoreAdapterStaticProtobufImports(t *testing.T) {
	rewritten := 0
	err := fs.WalkDir(implant.FS, "source", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			return nil
		}
		if testSliverStaticProtobufImport(t, name) {
			rewritten++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rewritten == 0 {
		t.Fatal("no upstream runtime imports were selected for the workspace")
	}
}

func testSliverStaticProtobufImport(t *testing.T, name string) bool {
	t.Helper()
	source, err := implant.FS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(source)
	canonical := protobufSourceImports(t, name, source)
	if canonical["github.com/sliverarmory/protoc-wasm/staticproto"] ||
		canonical["github.com/bishopfox/sliver/implant/sliver/source/protobufcodec"] {
		t.Fatalf("canonical implant source %s uses a static runtime adapter", name)
	}
	staged, err := protogen.RewriteRuntimeImports(name, source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, original) {
		t.Fatalf("staging modified canonical source %s", name)
	}
	if !canonical["google.golang.org/protobuf/proto"] {
		if !bytes.Equal(staged, source) {
			t.Fatalf("staging modified unrelated source %s", name)
		}
		return false
	}
	imports := protobufSourceImports(t, name, staged)
	if imports["google.golang.org/protobuf/proto"] || !imports["github.com/sliverarmory/protoc-wasm/staticproto"] {
		t.Fatalf("staged source %s did not select the static runtime", name)
	}
	return true
}

func protobufSourceImports(t *testing.T, name string, source []byte) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	imports := make(map[string]bool)
	for _, imp := range file.Imports {
		value, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		imports[value] = true
	}
	return imports
}

func TestSliverCoreAdapterProtobufProvenance(t *testing.T) {
	for _, includeDNS := range []bool{false, true} {
		t.Run(strconv.FormatBool(includeDNS), func(t *testing.T) {
			manifest := readProtobufGenerationProvenance(t, includeDNS)
			if manifest.Version != 1 || manifest.Mode != "static" || manifest.IncludeDNS != includeDNS ||
				manifest.Toolchain != protogen.Identity() || !strings.Contains(sliverToolchainIdentity(), manifest.Toolchain) {
				t.Fatalf("incorrect protobuf provenance: %+v", manifest)
			}
			assertProtobufProvenanceSchemas(t, manifest.Schemas, includeDNS)
		})
	}
}

func readProtobufGenerationProvenance(t *testing.T, includeDNS bool) protobufGenerationProvenance {
	t.Helper()
	project, err := workspace.New(t.TempDir(), "linux", "amd64", "protobuf-provenance")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordImplantProtobufGeneration(project, includeDNS); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(project.InputsDir, "protobuf-generation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest protobufGenerationProvenance
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func assertProtobufProvenanceSchemas(t *testing.T, schemas []protobufSchemaProvenance, includeDNS bool) {
	t.Helper()
	want := []string{"commonpb/common.proto", "sliverpb/sliver.proto"}
	if includeDNS {
		want = append(want, "dnspb/dns.proto")
	}
	if len(schemas) != len(want) {
		t.Fatalf("provenance has %d schemas, want %d", len(schemas), len(want))
	}
	for index, name := range want {
		source, err := protobufs.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(source)
		if schemas[index].Path != name || schemas[index].SHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("provenance did not bind schema %s", name)
		}
	}
}
