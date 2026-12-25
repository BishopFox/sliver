package aitools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	serverassets "github.com/bishopfox/sliver/server/assets"
)

func TestExecuteExtensionConfinesBOFFileArguments(t *testing.T) {
	for _, native := range []bool{true, false} {
		route := "legacy"
		if native {
			route = "native"
		}
		for _, source := range []string{"raw", "named", "default"} {
			for _, pathKind := range []string{"local", "absolute", "traversal", "symlink"} {
				t.Run(route+"/"+source+"/"+pathKind, func(t *testing.T) {
					executor, backend, toolArgs, localData, outsideData := newBOFFileExecutionFixture(t, native, source, pathKind)
					toolJSON, err := json.Marshal(toolArgs)
					if err != nil {
						t.Fatal(err)
					}
					_, err = executor.CallTool(context.Background(), "execute_extension", string(toolJSON))
					if pathKind != "local" {
						if err == nil {
							t.Fatal("expected outside-package file to be rejected")
						}
						if len(backend.callExtensionReqs) != 0 {
							t.Fatal("rejected file argument was dispatched to the target")
						}
						return
					}
					if err != nil {
						t.Fatalf("execute extension with package-local file: %v", err)
					}
					if len(backend.callExtensionReqs) != 1 {
						t.Fatalf("expected one extension call, got %d", len(backend.callExtensionReqs))
					}
					request := backend.callExtensionReqs[0]
					if request.IsBOF != native {
						t.Fatalf("unexpected BOF route: IsBOF = %v", request.IsBOF)
					}
					if !bytes.Contains(request.Args, localData) || bytes.Contains(request.Args, outsideData) {
						t.Fatalf("request did not contain only the package-local input: %x", request.Args)
					}
				})
			}
		}
	}
}

func newBOFFileExecutionFixture(t *testing.T, native bool, source, pathKind string) (*executor, *fakePackageBackend, executeExtensionArgs, []byte, []byte) {
	t.Helper()
	rootDir := t.TempDir()
	t.Setenv("SLIVER_ROOT_DIR", rootDir)
	extensionDir := filepath.Join(serverassets.GetAIExtensionsDir(), "file-bof")
	if err := os.MkdirAll(extensionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	localData := []byte("package-local BOF input\x00\xff")
	outsideData := []byte("outside-package canary")
	if err := os.WriteFile(filepath.Join(extensionDir, "input.bin"), localData, 0o600); err != nil {
		t.Fatal(err)
	}
	outsidePath := filepath.Join(filepath.Dir(extensionDir), "outside.bin")
	if err := os.WriteFile(outsidePath, outsideData, 0o600); err != nil {
		t.Fatal(err)
	}
	filePath := bofFileExecutionPath(t, extensionDir, outsidePath, pathKind)
	argument := &aiExtensionArgument{Name: "input", Type: "file"}
	toolArgs := executeExtensionArgs{CommandName: "file-bof"}
	switch source {
	case "raw":
		toolArgs.Args = []string{"--input", filePath}
	case "named":
		toolArgs.NamedArgs = map[string]any{"input": filePath}
	case "default":
		argument.Optional = true
		argument.Default = filePath
	}
	manifest := &aiExtensionManifest{
		Name: "file-bof",
		ExtCommand: []*aiExtensionCommand{{
			CommandName: "file-bof", Help: "File argument test", Entrypoint: "go",
			BOFExecutor: bofExecutorReflektor, DependsOn: "coff-loader",
			Files:     []*aiExtensionFile{{OS: "windows", Arch: "amd64", Path: "file.o"}},
			Arguments: []*aiExtensionArgument{argument},
		}},
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeAIExtensionFixture(t, "file-bof", "file.o", []byte("inert BOF fixture"), manifestData)
	writeAIExtensionFixture(t, "coff-loader", "loader.dll", []byte("inert loader fixture"), []byte(`{
		"name":"coff-loader",
		"commands":[{
			"command_name":"coff-loader","help":"Test loader","entrypoint":"LoadAndRun",
			"files":[{"os":"windows","arch":"amd64","path":"loader.dll"}]
		}]
	}`))
	session := &clientpb.Session{ID: "session-1", OS: "windows", Arch: "amd64"}
	if native {
		session.Capabilities = sliverpb.CapabilityBOFV1
	}
	backend := &fakePackageBackend{sessions: &clientpb.Sessions{Sessions: []*clientpb.Session{session}}}
	executor := &executor{
		backend:      backend,
		conversation: &clientpb.AIConversation{TargetSessionID: session.ID},
	}

	return executor, backend, toolArgs, localData, outsideData
}

func bofFileExecutionPath(t *testing.T, extensionDir, outsidePath, pathKind string) string {
	t.Helper()
	filePath := "input.bin"
	switch pathKind {
	case "absolute":
		filePath = outsidePath
	case "traversal":
		filePath = "../outside.bin"
	case "symlink":
		filePath = "escape.bin"
		if err := os.Symlink(outsidePath, filepath.Join(extensionDir, filePath)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	return filePath
}
