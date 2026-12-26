package aitools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	serverassets "github.com/bishopfox/sliver/server/assets"
)

func TestExecutePackageConfinesArtifacts(t *testing.T) {
	paths := []struct {
		name    string
		allowed bool
	}{
		{name: "local", allowed: true},
		{name: "leading-slash", allowed: true},
		{name: "backslash-subdir", allowed: true},
		{name: "forward-traversal"},
		{name: "backslash-traversal"},
		{name: "file-symlink"},
		{name: "directory-symlink"},
	}
	for _, route := range []string{"alias-sideload", "alias-assembly", "alias-reflective", "extension", "native-bof", "legacy-bof", "dependency"} {
		for _, path := range paths {
			t.Run(route+"/"+path.name, func(t *testing.T) {
				fixture := newPackageArtifactExecutionFixture(t, route, path.name)
				_, err := fixture.executor.CallTool(context.Background(), fixture.tool, `{"command_name":"artifact-test"}`)
				if !path.allowed {
					if err == nil {
						t.Fatal("expected outside-package artifact to be rejected")
					}
					if got := fixture.backend.artifactDispatchCount(); got != 0 {
						t.Fatalf("rejected artifact caused %d artifact-bearing requests", got)
					}
					return
				}
				if err != nil {
					t.Fatalf("execute package-local artifact: %v", err)
				}
				assertPackageArtifactExecution(t, fixture, route)
			})
		}
	}
}

type packageArtifactExecutionBackend struct {
	*fakePackageBackend
	sideloadReqs []*sliverpb.SideloadReq
	spawnDLLReqs []*sliverpb.InvokeSpawnDllReq
}

func (f *packageArtifactExecutionBackend) Sideload(_ context.Context, req *sliverpb.SideloadReq) (*sliverpb.Sideload, error) {
	f.sideloadReqs = append(f.sideloadReqs, req)
	return &sliverpb.Sideload{Response: &commonpb.Response{}}, nil
}

func (f *packageArtifactExecutionBackend) SpawnDll(_ context.Context, req *sliverpb.InvokeSpawnDllReq) (*sliverpb.SpawnDll, error) {
	f.spawnDLLReqs = append(f.spawnDLLReqs, req)
	return &sliverpb.SpawnDll{Response: &commonpb.Response{}}, nil
}

func (f *packageArtifactExecutionBackend) artifactDispatchCount() int {
	return len(f.executeAssemblyReqs) + len(f.sideloadReqs) + len(f.spawnDLLReqs) +
		len(f.registerExtensionReqs) + len(f.callExtensionReqs)
}

type packageArtifactExecutionFixture struct {
	executor   *executor
	backend    *packageArtifactExecutionBackend
	tool       string
	objectData []byte
	loaderData []byte
}

func newPackageArtifactExecutionFixture(t *testing.T, route, pathKind string) *packageArtifactExecutionFixture {
	t.Helper()
	t.Setenv("SLIVER_ROOT_DIR", t.TempDir())
	session := &clientpb.Session{ID: "artifact-session", OS: "windows", Arch: "amd64"}
	if route == "native-bof" {
		session.Capabilities = sliverpb.CapabilityBOFV1
	}
	backend := &packageArtifactExecutionBackend{fakePackageBackend: &fakePackageBackend{
		sessions: &clientpb.Sessions{Sessions: []*clientpb.Session{session}},
	}}
	fixture := &packageArtifactExecutionFixture{
		executor: &executor{backend: backend, conversation: &clientpb.AIConversation{TargetSessionID: session.ID}},
		backend:  backend, tool: "execute_extension",
		objectData: []byte("package object\x00\xff"), loaderData: []byte("package loader\x00\xfe"),
	}
	if strings.HasPrefix(route, "alias-") {
		fixture.tool = "execute_alias"
		writePackageArtifactAlias(t, route, pathKind, fixture.objectData)
	} else {
		writePackageArtifactExtension(t, route, pathKind, fixture)
	}
	return fixture
}

func writePackageArtifactAlias(t *testing.T, route, pathKind string, data []byte) {
	t.Helper()
	root := filepath.Join(serverassets.GetAIAliasesDir(), "artifact-test")
	artifactPath := packageArtifactExecutionPath(t, root, "artifact.dll", pathKind, data)
	manifest := &aiAliasManifest{
		Name: "artifact-test", CommandName: "artifact-test", Help: "Artifact confinement fixture", Entrypoint: "Run",
		IsAssembly: route == "alias-assembly", IsReflective: route == "alias-reflective",
		Files: []*aiAliasFile{{OS: "windows", Arch: "amd64", Path: artifactPath}},
	}
	writePackageArtifactManifest(t, filepath.Join(root, aiAliasManifestFileName), manifest)
}

func writePackageArtifactExtension(t *testing.T, route, pathKind string, fixture *packageArtifactExecutionFixture) {
	t.Helper()
	root := filepath.Join(serverassets.GetAIExtensionsDir(), "artifact-test")
	artifactName := "artifact.dll"
	if route != "extension" {
		artifactName = "artifact.o"
	}
	objectPathKind := pathKind
	if route == "dependency" {
		objectPathKind = "local"
	}
	artifactPath := packageArtifactExecutionPath(t, root, artifactName, objectPathKind, fixture.objectData)
	command := &aiExtensionCommand{
		CommandName: "artifact-test", Help: "Artifact confinement fixture", Entrypoint: "go",
		Files: []*aiExtensionFile{{OS: "windows", Arch: "amd64", Path: artifactPath}},
	}
	if route == "native-bof" {
		command.BOFExecutor = bofExecutorReflektor
	}
	if route == "legacy-bof" || route == "dependency" {
		command.BOFExecutor, command.DependsOn = bofExecutorCOFFLoader, "artifact-loader"
		loaderRoot := filepath.Join(serverassets.GetAIExtensionsDir(), "artifact-loader")
		loaderPathKind := "local"
		if route == "dependency" {
			loaderPathKind = pathKind
		}
		loaderPath := packageArtifactExecutionPath(t, loaderRoot, "loader.dll", loaderPathKind, fixture.loaderData)
		loader := &aiExtensionManifest{Name: "artifact-loader", ExtCommand: []*aiExtensionCommand{{
			CommandName: "artifact-loader", Help: "Loader fixture", Entrypoint: "LoadAndRun",
			Files: []*aiExtensionFile{{OS: "windows", Arch: "amd64", Path: loaderPath}},
		}}}
		writePackageArtifactManifest(t, filepath.Join(loaderRoot, aiExtensionManifestFileName), loader)
	}
	writePackageArtifactManifest(t, filepath.Join(root, aiExtensionManifestFileName), &aiExtensionManifest{
		Name: "artifact-test", ExtCommand: []*aiExtensionCommand{command},
	})
}

func packageArtifactExecutionPath(t *testing.T, root, name, pathKind string, data []byte) string {
	t.Helper()
	writePackageArtifactExecutionFile(t, filepath.Join(root, "data", name), data)
	outside := filepath.Join(filepath.Dir(root), "outside", name)
	writePackageArtifactExecutionFile(t, outside, []byte("outside-package artifact canary\x00\xfd"))
	switch pathKind {
	case "local":
		return "data/" + name
	case "leading-slash":
		return "/data/" + name
	case "backslash-subdir":
		return `data\` + name
	case "forward-traversal":
		return "../outside/" + name
	case "backslash-traversal":
		return `..\outside\` + name
	case "file-symlink":
		packageArtifactExecutionSymlink(t, outside, filepath.Join(root, name))
		return name
	case "directory-symlink":
		packageArtifactExecutionSymlink(t, filepath.Dir(outside), filepath.Join(root, "external"))
		return "external/" + name
	default:
		t.Fatalf("unknown artifact path kind %q", pathKind)
		return ""
	}
}

func packageArtifactExecutionSymlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatalf("create symlink: %v", err)
	}
}

func writePackageArtifactExecutionFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writePackageArtifactManifest[T *aiAliasManifest | *aiExtensionManifest](t *testing.T, path string, manifest T) {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writePackageArtifactExecutionFile(t, path, data)
}

func assertPackageArtifactExecution(t *testing.T, fixture *packageArtifactExecutionFixture, route string) {
	t.Helper()
	backend := fixture.backend
	switch route {
	case "alias-sideload":
		if len(backend.sideloadReqs) != 1 {
			t.Fatalf("expected one sideload request, got %d", len(backend.sideloadReqs))
		}
		assertPackageArtifactData(t, backend.sideloadReqs[0].Data, fixture.objectData)
	case "alias-assembly":
		if len(backend.executeAssemblyReqs) != 1 {
			t.Fatalf("expected one assembly request, got %d", len(backend.executeAssemblyReqs))
		}
		assertPackageArtifactData(t, backend.executeAssemblyReqs[0].Assembly, fixture.objectData)
	case "alias-reflective":
		if len(backend.spawnDLLReqs) != 1 {
			t.Fatalf("expected one reflective DLL request, got %d", len(backend.spawnDLLReqs))
		}
		assertPackageArtifactData(t, backend.spawnDLLReqs[0].Data, fixture.objectData)
	default:
		assertPackageExtensionArtifactExecution(t, fixture, route)
		return
	}
	if got := backend.artifactDispatchCount(); got != 1 {
		t.Fatalf("expected one artifact-bearing request, got %d", got)
	}
}

func assertPackageExtensionArtifactExecution(t *testing.T, fixture *packageArtifactExecutionFixture, route string) {
	t.Helper()
	backend := fixture.backend
	if len(backend.callExtensionReqs) != 1 {
		t.Fatalf("expected one extension call, got %d", len(backend.callExtensionReqs))
	}
	call := backend.callExtensionReqs[0]
	if route == "native-bof" {
		if !call.IsBOF || backend.artifactDispatchCount() != 1 {
			t.Fatal("native BOF used an unexpected dispatch route")
		}
		assertPackageArtifactData(t, call.BOFData, fixture.objectData)
		assertPackageArtifactData(t, call.Args, []byte{0, 0, 0, 0})
		return
	}
	if call.IsBOF || len(call.BOFData) != 0 || backend.artifactDispatchCount() != 2 || len(backend.registerExtensionReqs) != 1 {
		t.Fatal("extension used an unexpected dispatch route")
	}
	wantRegistered := fixture.objectData
	if route != "extension" {
		wantRegistered = fixture.loaderData
		assertLegacyPackageArtifact(t, call.Args, fixture.objectData)
	} else {
		assertPackageArtifactData(t, call.Args, nil)
	}
	assertPackageArtifactData(t, backend.registerExtensionReqs[0].Data, wantRegistered)
}

func assertLegacyPackageArtifact(t *testing.T, packed, want []byte) {
	t.Helper()
	reader := bytes.NewReader(packed)
	body := readBOFTestField(t, reader)
	if reader.Len() != 0 {
		t.Fatal("unexpected bytes after legacy BOF buffer")
	}
	reader = bytes.NewReader(body)
	assertPackageArtifactData(t, readBOFTestField(t, reader), []byte("go\x00"))
	assertPackageArtifactData(t, readBOFTestField(t, reader), want)
	assertPackageArtifactData(t, readBOFTestField(t, reader), []byte{0, 0, 0, 0})
	if reader.Len() != 0 {
		t.Fatal("unexpected legacy BOF fields")
	}
}

func assertPackageArtifactData(t *testing.T, got, want []byte) {
	t.Helper()
	if !bytes.Equal(got, want) {
		t.Fatalf("unexpected artifact bytes: got %x, want %x", got, want)
	}
}
