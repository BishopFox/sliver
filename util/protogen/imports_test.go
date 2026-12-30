package protogen

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

func TestRewriteRuntimeImports(t *testing.T) {
	for _, alias := range []string{"", "messages ", "proto ", ". ", "_ "} {
		for _, ending := range []struct{ name, value string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
			t.Run(strings.TrimSpace(alias)+"/"+ending.name, func(t *testing.T) {
				prefix := "//go:build linux" + ending.value + ending.value + "package sample" + ending.value + "import (" + ending.value + "\t" + alias
				suffix := " // runtime" + ending.value + ")" + ending.value +
					"// Keep google.golang.org/protobuf/proto as documentation." + ending.value +
					"const runtimePath = \"google.golang.org/protobuf/proto\"" + ending.value +
					"// {{if .Config.Debug}}" + ending.value + "func {{.Name}}() {}" + ending.value
				source := []byte(prefix + strconv.Quote(upstreamRuntime) + suffix)
				original := bytes.Clone(source)
				got, err := RewriteRuntimeImports("source/sample.go", source)
				if err != nil {
					t.Fatal(err)
				}
				replacement := strconv.Quote(staticRuntime)
				if alias == "" {
					replacement = "proto " + replacement
				}
				want := []byte(prefix + replacement + suffix)
				if !bytes.Equal(got, want) || !bytes.Equal(source, original) {
					t.Fatalf("rewrite changed more than the import spec:\n%s", got)
				}
				again, err := RewriteRuntimeImports("source/sample.go", got)
				if err != nil || !bytes.Equal(again, got) {
					t.Fatalf("rewrite is not idempotent: %v", err)
				}
			})
		}
	}
}

func TestRewriteRuntimeImportsRawPath(t *testing.T) {
	source := []byte("package sample\nimport `google.golang.org/protobuf/proto`\n")
	got, err := RewriteRuntimeImports("sample.go", source)
	if err != nil || string(got) != "package sample\nimport proto \"github.com/sliverarmory/protoc-wasm/staticproto\"\n" {
		t.Fatalf("rewrite raw import: %s: %v", got, err)
	}
}

func TestRewriteRuntimeImportsUnrelated(t *testing.T) {
	for _, source := range []string{
		"package sample\n",
		"package sample\nimport \"fmt\"\n",
		"package sample\nimport \"google.golang.org/protobuf/encoding/protojson\"\n",
		"package sample\n// google.golang.org/protobuf/proto\nconst path = \"google.golang.org/protobuf/proto\"\n",
	} {
		got, err := RewriteRuntimeImports("sample.go", []byte(source))
		if err != nil || string(got) != source {
			t.Fatalf("changed unrelated source: %s: %v", got, err)
		}
	}
}

func TestRewriteRuntimeImportsInvalid(t *testing.T) {
	for _, source := range []string{
		"package sample\nimport (\n",
		"package sample\nimport (\"google.golang.org/protobuf/proto\"; other \"google.golang.org/protobuf/proto\")\n",
	} {
		if _, err := RewriteRuntimeImports("sample.go", []byte(source)); err == nil {
			t.Fatalf("accepted invalid imports: %s", source)
		}
	}
}
