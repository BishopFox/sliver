package generate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/build"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	implant "github.com/bishopfox/sliver/implant/sliver"
	protobufs "github.com/bishopfox/sliver/protobuf"
	"github.com/bishopfox/sliver/protobuf/clientpb"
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

func TestSliverCoreAdapterStaticProtobufSelection(t *testing.T) {
	config := &clientpb.ImplantConfig{}
	for _, name := range []string{implantUpstreamCodec, dnsUpstreamCodec} {
		if _, include := sliverStagedPath(t.TempDir(), name, path.Base(name), config); include {
			t.Fatalf("upstream codec %s was selected for an implant workspace", name)
		}
	}
	for _, name := range []string{implantStaticCodec, dnsStaticCodec} {
		t.Run(name, func(t *testing.T) {
			source, err := implant.FS.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			original := bytes.Clone(source)
			staged, err := selectSliverStaticProtobufSource(name, source)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(source, original) {
				t.Fatal("codec selection modified canonical source")
			}
			directory := t.TempDir()
			if err := os.WriteFile(filepath.Join(directory, path.Base(name)), staged, 0600); err != nil {
				t.Fatal(err)
			}
			matches, err := build.Default.MatchFile(directory, path.Base(name))
			if err != nil || !matches {
				t.Fatalf("selected codec requires additional build tags: match=%t err=%v", matches, err)
			}
			if _, include := sliverStagedPath(directory, name, path.Base(name), config); !include {
				t.Fatal("static codec was excluded from staged source")
			}
		})
	}
	if _, err := selectSliverStaticProtobufSource(implantStaticCodec, []byte("package protobufcodec\n")); err == nil {
		t.Fatal("static codec with an unexpected build constraint was accepted")
	}
	unrelated := []byte("//go:build linux\n\npackage unrelated\n")
	got, err := selectSliverStaticProtobufSource("source/unrelated.go", unrelated)
	if err != nil || !bytes.Equal(got, unrelated) {
		t.Fatalf("codec selection modified unrelated source: %v", err)
	}
}

func TestSliverCoreAdapterStaticProtobufLineEndings(t *testing.T) {
	for _, name := range []string{implantStaticCodec, dnsStaticCodec} {
		for _, ending := range []struct{ name, value string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
			t.Run(name+"/"+ending.name, func(t *testing.T) {
				body := []byte("package protobufcodec" + ending.value + ending.value + "// Preserve the staged body." + ending.value)
				source := append([]byte("//go:build sliver_staticpb"+ending.value+ending.value), body...)
				original := bytes.Clone(source)
				got, err := selectSliverStaticProtobufSource(name, source)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, body) || !bytes.Equal(source, original) {
					t.Fatal("codec selection changed the body or original input")
				}
			})
		}
	}
}

func TestSliverCoreAdapterStaticProtobufConstraintGuards(t *testing.T) {
	for _, source := range []string{
		"//go:build other\r\n\r\npackage protobufcodec\r\n",
		"//go:build sliver_staticpb && windows\r\n\r\npackage protobufcodec\r\n",
		"//go:build sliver_staticpb\r\npackage protobufcodec\r\n",
		"//go:build sliver_staticpb\n",
	} {
		if _, err := selectSliverStaticProtobufSource(implantStaticCodec, []byte(source)); err == nil {
			t.Fatalf("accepted malformed codec constraint: %q", source)
		}
	}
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
