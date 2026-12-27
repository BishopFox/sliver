package generate

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGenerateSelectsRustCoreAndRetainsWorkspace(t *testing.T) {
	directory := t.TempDir()
	rpc := &generateCompatibilityRPC{
		generateName: "payload", workspacePath: "/server/slivers/darwin/arm64/payload/workspace",
		record: coreGenerateRecord("builtin/zerg", "darwin", "arm64"),
	}
	con := generateCompatibilityConsole(t, rpc)
	cmd := cleanupCommand(t, false)
	if err := cmd.Flags().Parse([]string{
		"--mtls", "localhost", "--save", directory, "--os", "mac", "--arch", "arm64",
		"--cleanup", "false", "--core", "builtin/zerg",
	}); err != nil {
		t.Fatal(err)
	}
	GenerateCmd(cmd, con, nil)
	checkSelectedCoreGenerateRequest(t, rpc.generateReq)
	if data, err := os.ReadFile(filepath.Join(directory, "payload")); err != nil || string(data) != "raw" {
		t.Fatalf("selected core artifact not saved: %q, %v", data, err)
	}
}

func checkSelectedCoreGenerateRequest(t *testing.T, request *clientpb.GenerateReq) {
	t.Helper()
	if request == nil || request.Config != nil || !request.RetainWorkspace || request.BuildRequest == nil {
		t.Fatalf("selected core did not use the neutral Generate request: %+v", request)
	}
	build := request.BuildRequest
	if build.Core.GetName() != "builtin/zerg" || build.Target.GOOS != "darwin" || build.Target.GOARCH != "arm64" ||
		build.Mode != "session" || build.Format != "exe" || build.Provider.GetMode() != "pinned" ||
		build.Provider.GetBuilder() != "server" || len(build.C2) != 1 ||
		build.C2[0].Protocol != "mtls" || build.C2[0].Address != "mtls://localhost:8888" {
		t.Fatalf("selected core request differs from CLI flags: %+v", build)
	}
}

func TestGenerateDefaultCoreKeepsLegacyRequest(t *testing.T) {
	for _, coreFlag := range []string{"", "builtin/sliver"} {
		t.Run(coreFlag, func(t *testing.T) {
			rpc := &generateCompatibilityRPC{
				generateName: "payload", workspacePath: "/server/slivers/darwin/arm64/payload/workspace",
			}
			con := generateCompatibilityConsole(t, rpc)
			cmd := cleanupCommand(t, false)
			args := []string{"--mtls", "localhost", "--save", filepath.Join(t.TempDir(), "payload"),
				"--os", "mac", "--arch", "arm64", "--cleanup", "false"}
			if coreFlag != "" {
				args = append(args, "--core", coreFlag)
			}
			if err := cmd.Flags().Parse(args); err != nil {
				t.Fatal(err)
			}
			GenerateCmd(cmd, con, nil)
			if rpc.generateReq == nil || rpc.generateReq.Config == nil || rpc.generateReq.BuildRequest != nil ||
				!rpc.generateReq.RetainWorkspace || rpc.generateReq.Config.GOOS != "darwin" ||
				rpc.generateReq.Config.GOARCH != "arm64" {
				t.Fatalf("default core changed legacy Generate request: %+v", rpc.generateReq)
			}
		})
	}
}

func TestGenerateSelectedCoreRPCErrorSavesNoArtifact(t *testing.T) {
	directory := t.TempDir()
	rpc := &generateCompatibilityRPC{generateErr: status.Error(codes.Unimplemented, "server has no core selection")}
	con := generateCompatibilityConsole(t, rpc)
	cmd := cleanupCommand(t, false)
	if err := cmd.Flags().Parse([]string{"--mtls", "localhost", "--save", directory,
		"--os", "mac", "--arch", "arm64", "--core", "builtin/zerg"}); err != nil {
		t.Fatal(err)
	}
	GenerateCmd(cmd, con, nil)
	if rpc.generateReq == nil || rpc.generateReq.BuildRequest == nil {
		t.Fatal("selected core was not sent to Generate RPC")
	}
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 0 {
		t.Fatalf("RPC error left output files: %v, %v", files, err)
	}
}

func TestGenerateSelectedCoreRejectsWrongBuildRecord(t *testing.T) {
	for _, test := range []struct {
		name     string
		mismatch func(*clientpb.BuildPlan)
	}{
		{"request core", func(plan *clientpb.BuildPlan) { plan.Request.Core.Name = "fixture/other" }},
		{"step core", func(plan *clientpb.BuildPlan) { plan.Steps[0].Spec.Name = "fixture/other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			record := coreGenerateRecord("builtin/zerg", "darwin", "arm64")
			test.mismatch(record.Plan)
			rpc := &generateCompatibilityRPC{generateName: "payload", record: record}
			con := generateCompatibilityConsole(t, rpc)
			cmd := cleanupCommand(t, false)
			if err := cmd.Flags().Parse([]string{"--mtls", "localhost", "--save", directory,
				"--os", "mac", "--arch", "arm64", "--core", "builtin/zerg"}); err != nil {
				t.Fatal(err)
			}
			err := generateWithCore(cmd, con, false, false)
			if rpc.generateReq == nil || rpc.recordRef.GetID() != record.GetID() {
				t.Fatalf("expected lookup of the returned build ID, got %v", rpc.recordRef)
			}
			if err == nil || err.Error() != "server build record does not match the selected core request" {
				t.Fatalf("expected the build record mismatch error, got %v", err)
			}
			files, err := os.ReadDir(directory)
			if err != nil || len(files) != 0 {
				t.Fatalf("mismatched core record left output files: %v, %v", files, err)
			}
		})
	}
}

func TestGeneratePlanUsesSelectedCore(t *testing.T) {
	cmd := cleanupCommand(t, false)
	if err := cmd.Flags().Parse([]string{"--mtls", "localhost", "--os", "mac", "--arch", "arm64",
		"--core", "builtin/zerg"}); err != nil {
		t.Fatal(err)
	}
	request, err := planRequestFromFlags(cmd, false)
	if err != nil {
		t.Fatal(err)
	}
	if request.Core.GetName() != "builtin/zerg" || request.GetProvider().GetMode() != "pinned" ||
		request.GetProvider().GetBuilder() != "server" {
		t.Fatalf("plan selected a different core or provider: %+v", request)
	}
	if err := cmd.Flags().Set("core", " "); err != nil {
		t.Fatal(err)
	}
	if _, err := planRequestFromFlags(cmd, false); err == nil || !strings.Contains(err.Error(), "--core cannot be empty") {
		t.Fatalf("blank core was accepted: %v", err)
	}
}

func TestGenerateSelectedCoreRejectsUnrepresentedSettings(t *testing.T) {
	for _, test := range []struct {
		name, flag, value string
	}{
		{"reconnect", "reconnect", "15"},
		{"wireguard", "wg", "example.test"},
		{"metadata", spoofMetadataFlagName, "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			rpc := &generateCompatibilityRPC{}
			con := generateCompatibilityConsole(t, rpc)
			cmd := cleanupCommand(t, false)
			if err := cmd.Flags().Parse([]string{"--mtls", "localhost", "--os", "mac", "--arch", "arm64",
				"--core", "builtin/zerg", "--" + test.flag, test.value}); err != nil {
				t.Fatal(err)
			}
			if _, err := planRequestFromFlags(cmd, false); err == nil {
				t.Fatalf("preview accepted unrepresented %s flag", test.name)
			}
			GenerateCmd(cmd, con, nil)
			if rpc.generateReq != nil {
				t.Fatalf("unrepresented %s flag reached Generate RPC", test.name)
			}
		})
	}
}

func TestGenerateSelectedCoreDefersTargetCapabilityToPlanner(t *testing.T) {
	cmd := cleanupCommand(t, false)
	if err := cmd.Flags().Parse([]string{"--mtls", "localhost", "--os", "freebsd", "--arch", "amd64",
		"--core", "builtin/example"}); err != nil {
		t.Fatal(err)
	}
	request, err := planRequestFromFlags(cmd, false)
	if err != nil {
		t.Fatalf("alternate core target was rejected by the Go compiler matrix: %v", err)
	}
	if request.Target.GOOS != "freebsd" || request.Core.GetName() != "builtin/example" {
		t.Fatalf("wrong alternate-core request: %+v", request)
	}
}

func coreGenerateRecord(core, goos, goarch string) *clientpb.BuildRecord {
	hash := sha256.Sum256([]byte("raw"))
	return &clientpb.BuildRecord{
		ID: "build-id", State: clientpb.BuildRecordState_BUILD_RECORD_SUCCEEDED,
		Plan: &clientpb.BuildPlan{
			Request: &clientpb.BuildRequest{
				Core:   &clientpb.BuildSpecRef{Name: core},
				Target: &clientpb.BuildTarget{GOOS: goos, GOARCH: goarch}, Mode: "session", Format: "exe",
			},
			Steps: []*clientpb.BuildPlanStep{{Kind: "core", Spec: &clientpb.BuildSpecRef{Name: core}}},
		},
		FinalArtifact: &clientpb.BuildArtifactMetadata{FileName: "payload", SizeBytes: 3,
			SHA256: hex.EncodeToString(hash[:]), Type: &clientpb.BuildArtifactType{Kind: "executable", GOOS: goos, GOARCH: goarch}},
	}
}
