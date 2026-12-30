package generate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	protobufs "github.com/bishopfox/sliver/protobuf"
	"github.com/bishopfox/sliver/server/build/core/workspace"
	"github.com/bishopfox/sliver/util/protogen"
)

const (
	implantUpstreamCodec = "source/protobufcodec/codec_upstream.go"
	implantStaticCodec   = "source/protobufcodec/codec_static.go"
	dnsUpstreamCodec     = "source/transports/dnsclient/protobuf_upstream.go"
	dnsStaticCodec       = "source/transports/dnsclient/protobuf_static.go"
)

func sliverUpstreamProtobufSource(path string) bool {
	return path == implantUpstreamCodec || path == dnsUpstreamCodec
}

func selectSliverStaticProtobufSource(path string, source []byte) ([]byte, error) {
	if path != implantStaticCodec && path != dnsStaticCodec {
		return source, nil
	}
	constraint, remaining, found := bytes.Cut(source, []byte("\n"))
	if !found || !bytes.Equal(bytes.TrimSuffix(constraint, []byte("\r")), []byte("//go:build sliver_staticpb")) {
		return nil, fmt.Errorf("static protobuf source %s has an unexpected build constraint", path)
	}
	separator, body, found := bytes.Cut(remaining, []byte("\n"))
	if !found || len(bytes.TrimSuffix(separator, []byte("\r"))) != 0 {
		return nil, fmt.Errorf("static protobuf source %s has no blank line after its build constraint", path)
	}
	// The private workspace contains only the selected implementation and can
	// therefore be rebuilt without an additional build tag. Preserve the body
	// byte-for-byte, including the checkout's LF or CRLF line endings.
	return body, nil
}

type protobufSchemaProvenance struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type protobufGenerationProvenance struct {
	Version    int                        `json:"version"`
	Toolchain  string                     `json:"toolchain"`
	Mode       string                     `json:"mode"`
	IncludeDNS bool                       `json:"includeDNS"`
	Schemas    []protobufSchemaProvenance `json:"schemas"`
}

func recordImplantProtobufGeneration(project *workspace.Workspace, includeDNS bool) error {
	manifest := protobufGenerationProvenance{
		Version: 1, Toolchain: protogen.Identity(), Mode: "static", IncludeDNS: includeDNS,
	}
	schemas := []string{"commonpb/common.proto", "sliverpb/sliver.proto"}
	if includeDNS {
		schemas = append(schemas, "dnspb/dns.proto")
	}
	for _, name := range schemas {
		source, err := protobufs.FS.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read protobuf provenance schema %s: %w", name, err)
		}
		digest := sha256.Sum256(source)
		manifest.Schemas = append(manifest.Schemas, protobufSchemaProvenance{Path: name, SHA256: hex.EncodeToString(digest[:])})
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode protobuf generation provenance: %w", err)
	}
	if _, err := project.WriteInput("protobuf-generation.json", append(data, '\n')); err != nil {
		return fmt.Errorf("write protobuf generation provenance: %w", err)
	}
	return nil
}
