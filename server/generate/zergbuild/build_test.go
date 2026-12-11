//go:build sliver_generate

package zergbuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/assets"
	"github.com/bishopfox/sliver/server/build/core/magebuild"
	"github.com/bishopfox/sliver/server/build/core/minimal"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/generate"
	"github.com/bishopfox/sliver/server/rpc"
)

type nativeZergBuildCase struct {
	mode   string
	c2     *clientpb.BuildC2Settings
	beacon *clientpb.BuildBeaconSettings
}

// TestZergNativeBuilds compiles the catalog's native target in both modes.
// The test runs on Darwin/arm64, Linux/amd64, Linux/arm64, and Windows/amd64
// CI workers so each tuple is checked on a matching compiler and binary parser.
func TestZergNativeBuilds(t *testing.T) {
	var native *zergTuple
	for _, tuple := range expectedZergTuples() {
		if tuple.target == (buildplan.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}) {
			native = &tuple
			break
		}
	}
	if native == nil {
		t.Skipf("Zerg does not advertise a native %s/%s build", runtime.GOOS, runtime.GOARCH)
	}
	assets.Setup(false, false)
	if _, err := magebuild.DiscoverRust(t.Context()); err != nil {
		requireOrSkipRust(t, fmt.Errorf("discover Rust tools: %w", err))
	}
	if _, available := minimal.ToolchainStatus(native.target); !available {
		requireOrSkipRust(t, fmt.Errorf("native Zerg toolchain unavailable for %s/%s", runtime.GOOS, runtime.GOARCH))
	}
	certs.SetupCAs()
	if _, err := db.LoadHTTPC2ConfigByName(consts.DefaultC2Profile); err != nil {
		if err := db.SaveHTTPC2Config(configs.GenerateDefaultHTTPC2Config()); err != nil {
			t.Fatalf("save default C2 profile: %v", err)
		}
	}

	for _, test := range []nativeZergBuildCase{
		{mode: "session"},
		{
			mode: "beacon",
			c2: &clientpb.BuildC2Settings{
				ConnectionStrategy: "sequential", ReconnectSeconds: 5, HTTPC2Profile: "default",
			},
			beacon: &clientpb.BuildBeaconSettings{IntervalSeconds: 13, JitterSeconds: 2},
		},
	} {
		t.Run(test.mode, func(t *testing.T) {
			runNativeZergBuild(t, native, test)
		})
	}
}

func runNativeZergBuild(t *testing.T, native *zergTuple, test nativeZergBuildCase) {
	t.Helper()
	name := fmt.Sprintf("zerg-%s-%s-%s-%d", runtime.GOOS, runtime.GOARCH, test.mode, time.Now().UnixNano())
	nameDir := name
	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(name))
		nameDir = hex.EncodeToString(sum[:16])
	}
	t.Cleanup(func() {
		_ = rpc.RemoveBuildByName(name)
		_ = os.RemoveAll(filepath.Join(generate.GetSliversDir(), runtime.GOOS, runtime.GOARCH, nameDir))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	server := &rpc.Server{}
	record, err := server.ExecuteBuild(ctx, &clientpb.BuildRequest{
		Name: name, Target: &clientpb.BuildTarget{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH},
		Mode: test.mode, Format: "exe", Core: &clientpb.BuildSpecRef{Name: "builtin/zerg"},
		C2:         []*clientpb.BuildEndpoint{{Protocol: "mtls", Address: "mtls://127.0.0.1:8888"}},
		C2Settings: test.c2, BeaconSettings: test.beacon,
		Provider: &clientpb.BuildProviderPolicy{Mode: "pinned", Builder: "server"},
	})
	if err != nil {
		t.Fatalf("build Zerg %s/%s %s: %v", runtime.GOOS, runtime.GOARCH, test.mode, err)
	}
	assertNativeZergBuildRecord(t, record, native, test)
	artifact, err := server.GetBuildArtifact(ctx, &clientpb.BuildRecordRef{ID: record.ID})
	if err != nil || artifact.GetFile() == nil || artifact.GetMetadata() == nil || len(artifact.File.Data) == 0 {
		t.Fatalf("retrieve Zerg artifact: artifact=%+v err=%v", artifact, err)
	}
	assertNativeZergArtifact(t, record, artifact, name)
	assertZergExecutable(t, artifact.File.Data, native.target)
}

func assertNativeZergBuildRecord(t *testing.T, record *clientpb.BuildRecord, native *zergTuple, test nativeZergBuildCase) {
	t.Helper()
	if record.GetState() != clientpb.BuildRecordState_BUILD_RECORD_SUCCEEDED ||
		record.GetPlan() == nil || record.Plan.GetRequest().GetMode() != test.mode ||
		len(record.Plan.GetSteps()) != 1 ||
		record.Plan.Steps[0].GetSpec().GetName() != "builtin/zerg" ||
		record.Plan.Steps[0].GetToolchain() != "rust" ||
		!slices.Equal(record.Plan.Steps[0].GetToolchainRequirements(), []string{"cargo", "rustc"}) ||
		record.GetFinalArtifact() == nil || record.FinalArtifact.GetType().GetKind() != "executable" ||
		record.FinalArtifact.Type.GetContainer() != native.container {
		t.Fatalf("unexpected Zerg build record: %+v", record)
	}
	assertNativeZergBuildSettings(t, record, test)
}

func assertNativeZergBuildSettings(t *testing.T, record *clientpb.BuildRecord, test nativeZergBuildCase) {
	t.Helper()
	if test.c2 != nil && record.Plan.Request.GetC2Settings().GetReconnectSeconds() != test.c2.ReconnectSeconds {
		t.Fatalf("reconnect option was not retained in the plan: %+v", record.Plan.Request.GetC2Settings())
	}
	if test.beacon != nil && (record.Plan.Request.GetBeaconSettings().GetIntervalSeconds() != test.beacon.IntervalSeconds ||
		record.Plan.Request.GetBeaconSettings().GetJitterSeconds() != test.beacon.JitterSeconds) {
		t.Fatalf("beacon options were not retained in the plan: %+v", record.Plan.Request.GetBeaconSettings())
	}
}

func assertNativeZergArtifact(t *testing.T, record *clientpb.BuildRecord, artifact *clientpb.BuildArtifactResponse, name string) {
	t.Helper()
	wantName := name
	if runtime.GOOS == "windows" {
		wantName += ".exe"
	}
	if artifact.File.Name != wantName || artifact.Metadata.GetFileName() != wantName ||
		artifact.Metadata.GetSizeBytes() != uint64(len(artifact.File.Data)) {
		t.Fatalf("unexpected Zerg artifact metadata: %+v", artifact.Metadata)
	}
	hash := sha256.Sum256(artifact.File.Data)
	wantHash := hex.EncodeToString(hash[:])
	if artifact.Metadata.GetSHA256() != wantHash || record.FinalArtifact.GetSHA256() != wantHash {
		t.Fatalf("Zerg artifact hash differs: computed=%s stored=%s record=%s",
			wantHash, artifact.Metadata.GetSHA256(), record.FinalArtifact.GetSHA256())
	}
}

func requireOrSkipRust(t *testing.T, err error) {
	t.Helper()
	if os.Getenv("SLIVER_REQUIRE_RUST_TEST") == "1" {
		t.Fatal(err)
	}
	t.Skip(err)
}

func assertZergExecutable(t *testing.T, data []byte, target buildplan.Target) {
	t.Helper()
	switch target.OS {
	case "darwin":
		binary, err := macho.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse Zerg Mach-O: %v", err)
		}
		defer func() { _ = binary.Close() }()
		if binary.Cpu != macho.CpuArm64 {
			t.Fatalf("Zerg Mach-O CPU = %s, want arm64", binary.Cpu)
		}
	case "linux":
		binary, err := elf.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse Zerg ELF: %v", err)
		}
		defer func() { _ = binary.Close() }()
		want := elf.EM_AARCH64
		if target.Arch == "amd64" {
			want = elf.EM_X86_64
		}
		if binary.Machine != want {
			t.Fatalf("Zerg ELF machine = %s, want %s", binary.Machine, want)
		}
	case "windows":
		binary, err := pe.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse Zerg PE: %v", err)
		}
		defer func() { _ = binary.Close() }()
		if binary.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
			t.Fatalf("Zerg PE machine = %#x, want amd64", binary.Machine)
		}
	default:
		t.Fatalf("unexpected Zerg target OS %q", target.OS)
	}
}
