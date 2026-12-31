package protogen

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	_ "github.com/bishopfox/sliver/protobuf/commonpb"
	_ "github.com/bishopfox/sliver/protobuf/dnspb"
	_ "github.com/bishopfox/sliver/protobuf/sliverpb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Compile the static bindings in a separate module because their import paths
// intentionally match the upstream bindings used by this test process.
func TestGenerateUpstreamWireCompatibility(t *testing.T) {
	messages := upstreamWireMessages(t)
	probe := buildStaticWireProbe(t, messages)
	exercised := make(map[protoreflect.FullName]bool, len(messages))
	for _, tc := range messages {
		t.Run(string(tc.descriptor.FullName()), func(t *testing.T) {
			for _, variant := range []string{"populated", "zero", "present-empty-nested"} {
				t.Run(variant, func(t *testing.T) {
					message := tc.messageType.New().Interface()
					switch variant {
					case "populated":
						populateWireMessage(message.ProtoReflect(), make(map[protoreflect.FullName]bool))
					case "present-empty-nested":
						populateEmptyNestedWireMessage(message.ProtoReflect())
					}
					exercised[tc.descriptor.FullName()] = true
					assertStaticWireRoundTrip(t, probe, string(tc.descriptor.FullName()), message)
				})
			}
		})
	}
	if len(exercised) != len(messages) {
		t.Fatalf("exercised %d of %d schema messages", len(exercised), len(messages))
	}
	t.Logf("exercised all %d schema messages", len(exercised))
}

type upstreamWireMessage struct {
	descriptor  protoreflect.MessageDescriptor
	messageType protoreflect.MessageType
	goType      reflect.Type
}

func upstreamWireMessages(t *testing.T) []upstreamWireMessage {
	t.Helper()
	files := []string{
		"commonpb/common.proto",
		"sliverpb/sliver.proto",
		"dnspb/dns.proto",
	}
	var messages []upstreamWireMessage
	seen := make(map[protoreflect.FullName]bool)
	var visit func(protoreflect.MessageDescriptors)
	visit = func(descriptors protoreflect.MessageDescriptors) {
		for i := 0; i < descriptors.Len(); i++ {
			descriptor := descriptors.Get(i)
			if !descriptor.IsMapEntry() {
				if seen[descriptor.FullName()] {
					t.Fatalf("duplicate schema message %s", descriptor.FullName())
				}
				seen[descriptor.FullName()] = true
				messageType, err := protoregistry.GlobalTypes.FindMessageByName(descriptor.FullName())
				if err != nil {
					t.Fatalf("find upstream Go type for %s: %v", descriptor.FullName(), err)
				}
				goType := reflect.TypeOf(messageType.New().Interface())
				if goType.Kind() != reflect.Pointer || goType.Elem().Kind() != reflect.Struct {
					t.Fatalf("unexpected upstream Go type for %s: %s", descriptor.FullName(), goType)
				}
				messages = append(messages, upstreamWireMessage{
					descriptor:  descriptor,
					messageType: messageType,
					goType:      goType.Elem(),
				})
			}
			visit(descriptor.Messages())
		}
	}
	for _, name := range files {
		file, err := protoregistry.GlobalFiles.FindFileByPath(name)
		if err != nil {
			t.Fatalf("find upstream schema %s: %v", name, err)
		}
		visit(file.Messages())
	}
	if !seen["sliverpb.RegistryDeleteKeyReq"] {
		t.Fatal("schema enumeration omitted sliverpb.RegistryDeleteKeyReq")
	}
	return messages
}

func buildStaticWireProbe(t *testing.T, messages []upstreamWireMessage) string {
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
	if err := os.WriteFile(filepath.Join(workspace, "main.go"), []byte(staticWireProbeSource(messages)), 0600); err != nil {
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

func staticWireProbeSource(messages []upstreamWireMessage) string {
	packages := make(map[string]bool)
	for _, message := range messages {
		packages[message.goType.PkgPath()] = true
	}
	imports := make([]string, 0, len(packages))
	for pkg := range packages {
		imports = append(imports, pkg)
	}
	sort.Strings(imports)
	var importCases strings.Builder
	for _, pkg := range imports {
		fmt.Fprintf(&importCases, "\t%s\n", strconv.Quote(pkg))
	}
	var switchCases strings.Builder
	for _, message := range messages {
		fmt.Fprintf(&switchCases, "\tcase %s: message = &%s.%s{}\n",
			strconv.Quote(string(message.descriptor.FullName())),
			path.Base(message.goType.PkgPath()), message.goType.Name())
	}
	return strings.NewReplacer(
		"// @IMPORTS@", importCases.String(),
		"// @CASES@", switchCases.String(),
	).Replace(staticWireProbe)
}

func populateWireMessage(message protoreflect.Message, ancestors map[protoreflect.FullName]bool) {
	name := message.Descriptor().FullName()
	if ancestors[name] {
		return
	}
	ancestors[name] = true
	defer delete(ancestors, name)

	fields := message.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		switch {
		case field.IsMap():
			values := message.Mutable(field).Map()
			for j := 0; j < 2; j++ {
				value := values.NewValue()
				if isWireMessage(field.MapValue()) {
					if ancestors[field.MapValue().Message().FullName()] {
						continue
					}
					populateWireMessage(value.Message(), ancestors)
				} else {
					value = wireScalarValue(field.MapValue(), j)
				}
				values.Set(wireScalarValue(field.MapKey(), j).MapKey(), value)
			}
		case field.IsList():
			values := message.Mutable(field).List()
			for j := 0; j < 2; j++ {
				value := values.NewElement()
				if isWireMessage(field) {
					if ancestors[field.Message().FullName()] {
						continue
					}
					populateWireMessage(value.Message(), ancestors)
				} else {
					value = wireScalarValue(field, j)
				}
				values.Append(value)
			}
		case isWireMessage(field):
			if ancestors[field.Message().FullName()] {
				continue
			}
			value := message.NewField(field)
			populateWireMessage(value.Message(), ancestors)
			message.Set(field, value)
		default:
			message.Set(field, wireScalarValue(field, 0))
		}
	}
}

func populateEmptyNestedWireMessage(message protoreflect.Message) {
	fields := message.Descriptor().Fields()
	for index := 0; index < fields.Len(); index++ {
		field := fields.Get(index)
		if isWireMessage(field) && !field.IsList() && !field.IsMap() {
			message.Set(field, message.NewField(field))
		}
	}
}

func isWireMessage(field protoreflect.FieldDescriptor) bool {
	return field.Kind() == protoreflect.MessageKind || field.Kind() == protoreflect.GroupKind
}

func wireScalarValue(field protoreflect.FieldDescriptor, index int) protoreflect.Value {
	switch field.Kind() {
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(index%2 == 0)
	case protoreflect.EnumKind:
		values := field.Enum().Values()
		value := values.Get(0)
		for i := 0; i < values.Len(); i++ {
			if values.Get(i).Number() != 0 {
				value = values.Get(i)
				break
			}
		}
		return protoreflect.ValueOfEnum(value.Number())
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return protoreflect.ValueOfInt32(int32(-12345 - index))
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return protoreflect.ValueOfInt64(int64(-1234567890123) - int64(index))
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return protoreflect.ValueOfUint32(^uint32(0) - uint32(index))
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return protoreflect.ValueOfUint64(^uint64(0) - uint64(index))
	case protoreflect.FloatKind:
		return protoreflect.ValueOfFloat32(float32(123.5 + float64(index)))
	case protoreflect.DoubleKind:
		return protoreflect.ValueOfFloat64(-123456.75 - float64(index))
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(fmt.Sprintf("%s-value-%d-\u00e9", field.Name(), index))
	case protoreflect.BytesKind:
		return protoreflect.ValueOfBytes([]byte{0, byte(index + 1), 0x7f, 0x80, 0xff})
	default:
		panic(fmt.Sprintf("unsupported scalar kind %s for %s", field.Kind(), field.FullName()))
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

    "github.com/sliverarmory/protoc-wasm/staticproto"
// @IMPORTS@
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
// @CASES@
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
