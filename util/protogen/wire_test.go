package protogen

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/dnspb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// Compile the static bindings in a separate module because their import paths
// intentionally match the upstream bindings used by this test process.
func TestGenerateUpstreamWireCompatibility(t *testing.T) {
	probe := buildStaticWireProbe(t)
	cases := []struct {
		name    string
		message proto.Message
	}{
		{"ping", &sliverpb.Ping{Nonce: -12345, Request: &commonpb.Request{Async: true, Timeout: 1 << 35, BeaconID: "beacon", SessionID: "session"}, Response: &commonpb.Response{Err: "test response", Async: true, BeaconID: "beacon", TaskID: "task"}}},
		{"file-info", &sliverpb.FileInfo{Name: "large-file", Size: 1 << 40, ModTime: 1700000000, Mode: "-rw-------", Uid: "1000", Gid: "1000"}},
		{"ps", &sliverpb.Ps{Processes: []*commonpb.Process{
			{Pid: 123, Ppid: 1, Executable: "one", Owner: "user", Architecture: "amd64", CmdLine: []string{"one", "--argument", "value with spaces"}},
			{Pid: 456, Ppid: 123, Executable: "two", SessionID: 7, CmdLine: []string{"two", ""}},
		}, Response: &commonpb.Response{TaskID: "processes"}}},
		{"dns", &dnspb.DNSMessage{Type: dnspb.DNSMessageType(12345), ID: 0x12345678, Start: 127, Stop: 16384, Size: 1 << 31, Data: []byte{0, 1, 127, 128, 255}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertStaticWireRoundTrip(t, probe, tc.name, tc.message)
		})
	}
}

func buildStaticWireProbe(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	if err := Generate(t.Context(), workspace, true); err != nil {
		t.Fatal(err)
	}
	stageStaticWireRuntime(t, root, workspace)
	if err := os.WriteFile(filepath.Join(workspace, "main.go"), []byte(staticWireProbe), 0600); err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	probe := filepath.Join(workspace, "wire-probe"+suffix)
	goTool, goRoot := staticWireGoTool(t)
	build := exec.CommandContext(t.Context(), goTool, "build", "-mod=vendor", "-o", probe, ".")
	build.Dir = workspace
	build.Env = append(os.Environ(), "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH, "GOROOT="+goRoot, "CGO_ENABLED=0", "GOPROXY=off", "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build isolated static probe: %v\n%s", err, output)
	}
	return probe
}

func staticWireGoTool(t *testing.T) (string, string) {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), goTool, "env", "GOROOT")
	command.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	output, err := command.Output()
	if err != nil {
		t.Fatalf("query Go toolchain root: %v", err)
	}
	goRoot := strings.TrimSpace(string(output))
	if goRoot == "" {
		t.Fatal("go env GOROOT returned an empty path")
	}
	return goTool, goRoot
}

func stageStaticWireRuntime(t *testing.T, root, workspace string) {
	t.Helper()
	implantVendor := filepath.Join(root, "implant", "sliver", "vendor")
	modules, err := os.ReadFile(filepath.Join(implantVendor, "modules.txt"))
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/sliverarmory/protoc-wasm"
	var version string
	for _, line := range strings.Split(string(modules), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "#" && fields[1] == module {
			version = fields[2]
			break
		}
	}
	if version == "" {
		t.Fatal("vendored protoc-wasm version is missing")
	}
	if err := os.WriteFile(filepath.Join(workspace, "go.mod"), []byte(fmt.Sprintf("module github.com/bishopfox/sliver\n\ngo 1.27.3\n\nrequire %s %s\n", module, version)), 0600); err != nil {
		t.Fatal(err)
	}
	runtimePath := filepath.Join("vendor", filepath.FromSlash(module), "staticproto")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(workspace, runtimePath)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(workspace, runtimePath), os.DirFS(filepath.Join(implantVendor, filepath.FromSlash(module), "staticproto"))); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf("# %s %s\n## explicit; go 1.25.0\n%s/staticproto\n%s/staticproto/wire\n", module, version, module, module)
	if err := os.WriteFile(filepath.Join(workspace, "vendor", "modules.txt"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertStaticWireRoundTrip(t *testing.T, probe, name string, message proto.Message) {
	t.Helper()
	want := proto.Clone(message)
	unknown := protowire.AppendVarint(protowire.AppendTag(nil, 777, protowire.VarintType), 12345)
	want.ProtoReflect().SetUnknown(unknown)
	wire, err := (proto.MarshalOptions{Deterministic: true}).Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	wire = append(wire, unknown...)
	command := exec.CommandContext(t.Context(), probe, name)
	command.Stdin = strings.NewReader(hex.EncodeToString(wire))
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("static wire round trip: %v\n%s", err, stderr.String())
	}
	returned, err := hex.DecodeString(strings.TrimSpace(string(output)))
	if err != nil {
		t.Fatalf("invalid probe output: %v", err)
	}
	got := message.ProtoReflect().New().Interface()
	if err := proto.Unmarshal(returned, got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(want, got) {
		t.Fatalf("upstream/static round trip changed the message:\nwant %v\ngot  %v", want, got)
	}
	if !bytes.Equal(wire, returned) {
		t.Fatalf("deterministic wire bytes changed:\nwant %x\ngot  %x", wire, returned)
	}
}

const staticWireProbe = `package main

import (
    "encoding/hex"
    "fmt"
    "io"
    "os"
    "strings"

    "github.com/bishopfox/sliver/protobuf/dnspb"
    "github.com/bishopfox/sliver/protobuf/sliverpb"
    "github.com/sliverarmory/protoc-wasm/staticproto"
)

func main() {
    if err := run(); err != nil {
        fmt.Fprintln(os.Stderr, err)
        os.Exit(1)
    }
}

func run() error {
    var message staticproto.Message
    switch os.Args[1] {
    case "ping": message = &sliverpb.Ping{}
    case "file-info": message = &sliverpb.FileInfo{}
    case "ps": message = &sliverpb.Ps{}
    case "dns": message = &dnspb.DNSMessage{}
    default: return fmt.Errorf("unknown fixture %q", os.Args[1])
    }
    input, err := io.ReadAll(os.Stdin)
    if err != nil { return err }
    wire, err := hex.DecodeString(strings.TrimSpace(string(input)))
    if err != nil { return err }
    if err := staticproto.Unmarshal(wire, message); err != nil { return err }
    output, err := (staticproto.MarshalOptions{Deterministic: true}).Marshal(message)
    if err != nil { return err }
    _, err = fmt.Fprintln(os.Stdout, hex.EncodeToString(output))
    return err
}
`
