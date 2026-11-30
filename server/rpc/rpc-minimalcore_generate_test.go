//go:build sliver_generate

package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"github.com/bishopfox/sliver/server/build/core/magebuild"
	"github.com/bishopfox/sliver/server/build/core/minimal"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
	buildprofile "github.com/bishopfox/sliver/server/build/profile"
	"github.com/bishopfox/sliver/server/c2"
	"github.com/bishopfox/sliver/server/core"
)

func requireM7RustToolchain(t *testing.T) {
	t.Helper()
	if _, err := magebuild.DiscoverRust(t.Context()); err != nil {
		if os.Getenv("SLIVER_REQUIRE_RUST_TEST") == "1" {
			t.Fatalf("required Rust toolchain unavailable: %v", err)
		}
		t.Skipf("minimal Rust core requires an installed toolchain: %v", err)
	}
	if _, available := minimal.ToolchainStatus(buildplan.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}); !available {
		if os.Getenv("SLIVER_REQUIRE_RUST_TEST") == "1" {
			t.Fatal("required native Rust core build tools are unavailable")
		}
		t.Skip("minimal Rust core requires native build tools")
	}
}

func supportsNativeZergTarget() bool {
	switch runtime.GOOS {
	case "darwin":
		return runtime.GOARCH == "arm64"
	case "linux":
		return runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"
	case "windows":
		return runtime.GOARCH == "amd64"
	default:
		return false
	}
}

// TestM7MinimalCoreLiveMTLSPing proves that an installed core outside the
// Sliver adapter can build, register over the existing wire protocol, and
// answer a real operator RPC. It runs only on the fixture's native targets.

//nolint:gocyclo // The test follows the same fixture through build, connection, and cleanup.
func TestM7MinimalCoreLiveMTLSPing(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("Zerg does not support this OS")
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH != "arm64" ||
		runtime.GOOS == "linux" && runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" ||
		runtime.GOOS == "windows" && runtime.GOARCH != "amd64" {
		t.Skip("Zerg does not support this architecture")
	}
	requireM7RustToolchain(t)
	setupGenerateSpoofTest(t)
	// The ordinary listener binds all interfaces and uses an empty certificate
	// name. The implant still connects through its configured endpoint.
	port := startM7MinimalCoreMTLS(t, "")

	name := fmt.Sprintf("m7-minimal-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = RemoveBuildByName(name) })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	rpc := &Server{}
	shipped, err := rpc.GetBuildProfile(ctx, &clientpb.BuildProfileRef{Name: buildprofile.DefaultZergProfileName})
	if err != nil {
		t.Fatalf("get shipped Rust profile: %v", err)
	}
	profile, err := buildprofile.Parse([]byte(shipped.YAML))
	if err != nil {
		t.Fatalf("parse shipped Rust profile: %v", err)
	}
	if profile.Target != (buildplan.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}) {
		t.Fatalf("shipped Rust profile target = %+v, want native target", profile.Target)
	}
	profile.Metadata.Revision++
	profile.C2.Endpoints[0].Address = fmt.Sprintf("mtls://127.0.0.1:%d", port)
	profileYAML, err := buildprofile.CanonicalYAML(profile)
	if err != nil {
		t.Fatalf("configure shipped Rust profile endpoint: %v", err)
	}
	if _, err := rpc.ImportBuildProfile(ctx, &clientpb.BuildProfileImportRequest{YAML: string(profileYAML)}); err != nil {
		t.Fatalf("import Rust profile with test endpoint: %v", err)
	}
	record, err := rpc.ExecuteProfileBuild(ctx, &clientpb.BuildProfileExecuteRequest{
		Name: buildprofile.DefaultZergProfileName, BuildName: name,
	})
	if err != nil {
		t.Fatalf("build minimal core: %v", err)
	}
	if record.State != clientpb.BuildRecordState_BUILD_RECORD_SUCCEEDED || record.Plan == nil ||
		len(record.Plan.Steps) != 1 || record.Plan.Steps[0].Spec == nil ||
		record.Plan.Steps[0].Spec.Name != "builtin/zerg" ||
		record.Plan.Steps[0].Toolchain != "rust" ||
		!slices.Equal(record.Plan.Steps[0].ToolchainRequirements, []string{"cargo", "rustc"}) ||
		record.Plan.Steps[0].Output.GetGoBuildMode() != "" ||
		record.FinalArtifact == nil || record.FinalArtifact.Type == nil ||
		record.FinalArtifact.Type.Kind != "executable" {
		t.Fatalf("minimal core did not produce a frozen executable record: %+v", record)
	}
	artifact, err := rpc.GetBuildArtifact(ctx, &clientpb.BuildRecordRef{ID: record.ID})
	if err != nil || artifact.File == nil || artifact.Metadata == nil || len(artifact.File.Data) == 0 {
		t.Fatalf("get minimal core artifact: %+v, %v", artifact, err)
	}
	if artifact.File.Name == "" || filepath.Base(artifact.File.Name) != artifact.File.Name {
		t.Fatalf("unsafe artifact filename %q", artifact.File.Name)
	}
	hash := sha256.Sum256(artifact.File.Data)
	if want := hex.EncodeToString(hash[:]); artifact.Metadata.SHA256 != want || record.FinalArtifact.SHA256 != want {
		t.Fatalf("minimal core artifact SHA-256 differs: record=%s retrieved=%s computed=%s",
			record.FinalArtifact.SHA256, artifact.Metadata.SHA256, want)
	}
	assertM7MinimalCoreLivePing(t, name, artifact.File.Name, artifact.File.Data, artifact.Metadata.SHA256)
}

// TestM7MinimalCoreAdvertisedTargets compiles the Rust toolchain tuple that
// this builder can execute and verifies its native artifact format.

func TestM7MinimalCoreAdvertisedTargets(t *testing.T) {
	if !supportsNativeZergTarget() {
		t.Skip("minimal Rust core does not support this native target")
	}
	requireM7RustToolchain(t)
	setupGenerateSpoofTest(t)
	container := "elf"
	switch runtime.GOOS {
	case "darwin":
		container = "macho"
	case "windows":
		container = "pe"
	}
	name := fmt.Sprintf("m7-matrix-%s-%s-%d", runtime.GOOS, runtime.GOARCH, time.Now().UnixNano())
	t.Cleanup(func() { _ = RemoveBuildByName(name) })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	rpc := &Server{}
	record, err := rpc.ExecuteBuild(ctx, &clientpb.BuildRequest{
		Name: name, Target: &clientpb.BuildTarget{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH},
		Mode: "session", Format: "exe", Core: &clientpb.BuildSpecRef{Name: "builtin/zerg"},
		C2:       []*clientpb.BuildEndpoint{{Protocol: "mtls", Address: "mtls://127.0.0.1:8888"}},
		Provider: &clientpb.BuildProviderPolicy{Mode: "pinned", Builder: "server"},
	})
	assertM7NativeBuildRecord(t, record, err, container)
	artifact, err := rpc.GetBuildArtifact(ctx, &clientpb.BuildRecordRef{ID: record.ID})
	if err != nil || artifact.File == nil || artifact.Metadata == nil {
		t.Fatalf("get native Rust artifact: %+v, %v", artifact, err)
	}
	assertM7NativeArtifactHash(t, record, artifact)
	assertM7NativeArtifactFormat(t, artifact.File.Data, container)
	t.Logf("%s/%s Rust artifact: %d bytes, SHA-256 %s", runtime.GOOS, runtime.GOARCH,
		len(artifact.File.Data), artifact.Metadata.SHA256)
}

func assertM7NativeBuildRecord(t *testing.T, record *clientpb.BuildRecord, err error, container string) {
	t.Helper()
	if err != nil || record.State != clientpb.BuildRecordState_BUILD_RECORD_SUCCEEDED ||
		record.Plan == nil || len(record.Plan.Steps) != 1 ||
		record.Plan.Steps[0].Toolchain != "rust" ||
		!slices.Equal(record.Plan.Steps[0].ToolchainRequirements, []string{"cargo", "rustc"}) ||
		record.FinalArtifact == nil || record.FinalArtifact.Type == nil ||
		record.FinalArtifact.Type.Container != container || record.FinalArtifact.Type.GoBuildMode != "" {
		t.Fatalf("build native Rust target %s/%s: record=%+v err=%v", runtime.GOOS, runtime.GOARCH, record, err)
	}
}

func assertM7NativeArtifactHash(t *testing.T, record *clientpb.BuildRecord, artifact *clientpb.BuildArtifactResponse) {
	t.Helper()
	hash := sha256.Sum256(artifact.File.Data)
	if want := hex.EncodeToString(hash[:]); artifact.Metadata.SHA256 != want || record.FinalArtifact.SHA256 != want {
		t.Fatalf("native Rust target SHA-256 mismatch: record=%s retrieved=%s computed=%s",
			record.FinalArtifact.SHA256, artifact.Metadata.SHA256, want)
	}
}

func assertM7NativeArtifactFormat(t *testing.T, data []byte, container string) {
	t.Helper()
	switch container {
	case "elf":
		parsed, err := elf.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse ELF: %v", err)
		}
		defer func() { _ = parsed.Close() }()
		wantMachine := elf.EM_AARCH64
		if runtime.GOARCH == "amd64" {
			wantMachine = elf.EM_X86_64
		}
		if parsed.Machine != wantMachine {
			t.Fatalf("ELF machine = %s, want %s", parsed.Machine, wantMachine)
		}
	case "macho":
		parsed, err := macho.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse Mach-O: %v", err)
		}
		defer func() { _ = parsed.Close() }()
		if parsed.Cpu != macho.CpuArm64 {
			t.Fatalf("Mach-O CPU = %s, want arm64", parsed.Cpu)
		}
	case "pe":
		parsed, err := pe.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse PE: %v", err)
		}
		defer func() { _ = parsed.Close() }()
		if parsed.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
			t.Fatalf("PE machine = %#x, want amd64", parsed.Machine)
		}
	}
}

// startM7MinimalCoreLoopbackMTLS creates only a test-owned localhost listener.
// Callers initialize server CAs before invoking it.
func startM7MinimalCoreLoopbackMTLS(t *testing.T) int {
	t.Helper()
	return startM7MinimalCoreMTLS(t, "127.0.0.1")
}

// startM7MinimalCoreMTLS creates a test-owned listener. An empty bind host
// exercises Sliver's default mTLS certificate name.
func startM7MinimalCoreMTLS(t *testing.T, bindHost string) int {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	job, err := c2.StartMTLSListenerJob(&clientpb.MTLSListenerReq{Host: bindHost, Port: uint32(port)})
	if err != nil {
		t.Fatalf("start loopback mTLS listener: %v", err)
	}
	t.Cleanup(func() {
		select {
		case job.JobCtrl <- true:
		case <-time.After(2 * time.Second):
			t.Error("mTLS listener did not stop")
		}
	})
	return port
}

// assertM7MinimalCoreLivePing runs an accepted artifact with a private process
// environment and proves its declared Ping capability over the live listener.

//nolint:gocyclo // Process lifecycle, registration, and reply checks share the same test deadline.
func assertM7MinimalCoreLivePing(t *testing.T, name string, fileName string, data []byte, sha256Hex string) {
	t.Helper()
	if fileName == "" || filepath.Base(fileName) != fileName {
		t.Fatalf("unsafe artifact filename %q", fileName)
	}
	path := filepath.Join(t.TempDir(), fileName)
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}

	prior := make(map[string]bool)
	for _, session := range core.Sessions.All() {
		prior[session.ID] = true
	}
	registeredSessionID := ""
	t.Cleanup(func() {
		if registeredSessionID != "" {
			core.Sessions.Remove(registeredSessionID)
		}
	})
	processCtx, stopProcess := context.WithCancel(context.Background())
	command := exec.CommandContext(processCtx, path)
	processDir := t.TempDir()
	const markerName = "zerg-fs-marker.txt"
	if err := os.WriteFile(filepath.Join(processDir, markerName), []byte("file-system-rpc"), 0600); err != nil {
		t.Fatal(err)
	}
	command.Dir = processDir
	command.Env = zergTestProcessEnv(t)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		stopProcess()
		t.Fatalf("start minimal core artifact: %v", err)
	}
	processDone := make(chan error, 1)
	go func() { processDone <- command.Wait() }()
	processExited := false
	t.Cleanup(func() {
		stopProcess()
		if processExited {
			return
		}
		select {
		case <-processDone:
		case <-time.After(5 * time.Second):
			t.Error("minimal core process did not stop")
		}
	})

	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	var session *core.Session
	for session == nil {
		for _, candidate := range core.Sessions.All() {
			if !prior[candidate.ID] && candidate.Name == name {
				session = candidate
				break
			}
		}
		if session != nil {
			break
		}
		select {
		case err := <-processDone:
			processExited = true
			t.Fatalf("minimal core exited before registration: %v, stderr=%s", err, stderr.String())
		case <-deadline.C:
			t.Fatalf("minimal core did not register a session; stderr=%s", stderr.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	registeredSessionID = session.ID
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	}
	versionMarker := " kernel "
	if runtime.GOOS == "windows" {
		versionMarker = " build "
	}
	if session.OS != runtime.GOOS || session.Arch != runtime.GOARCH ||
		!strings.Contains(session.Version, versionMarker) ||
		!strings.Contains(session.Version, arch) {
		t.Fatalf("registered Rust session has incomplete OS details: %+v", session)
	}
	pingCtx, pingCancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer pingCancel()
	const nonce = int32(0x5a17c0de)
	rpc := &Server{}
	response, err := rpc.Ping(pingCtx, &sliverpb.Ping{
		Nonce: nonce, Request: &commonpb.Request{SessionID: session.ID, Timeout: int64(5 * time.Second)},
	})
	if err != nil || response == nil || response.Nonce != nonce {
		t.Fatalf("minimal core sliver-v1 Ping failed: response=%+v err=%v stderr=%s", response, err, stderr.String())
	}
	fsCtx, fsCancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer fsCancel()
	pwd, err := rpc.Pwd(fsCtx, &sliverpb.PwdReq{
		Request: &commonpb.Request{SessionID: session.ID, Timeout: int64(5 * time.Second)},
	})
	if err != nil || pwd.GetResponse().GetErr() != "" {
		t.Fatalf("minimal core Pwd failed: response=%+v err=%v stderr=%s", pwd, err, stderr.String())
	}
	gotDir, gotErr := os.Stat(pwd.Path)
	wantDir, wantErr := os.Stat(processDir)
	if gotErr != nil || wantErr != nil || !os.SameFile(gotDir, wantDir) {
		t.Fatalf("minimal core Pwd = %q, want process directory %q: gotErr=%v wantErr=%v", pwd.Path, processDir, gotErr, wantErr)
	}
	listing, err := rpc.Ls(fsCtx, &sliverpb.LsReq{
		Path:    processDir,
		Request: &commonpb.Request{SessionID: session.ID, Timeout: int64(5 * time.Second)},
	})
	if err != nil || listing.GetResponse().GetErr() != "" || !listing.GetExists() {
		t.Fatalf("minimal core Ls failed: response=%+v err=%v stderr=%s", listing, err, stderr.String())
	}
	foundMarker := false
	for _, file := range listing.Files {
		if file.GetName() == markerName && !file.GetIsDir() {
			foundMarker = true
			break
		}
	}
	if !foundMarker {
		t.Fatalf("minimal core Ls omitted %s: %+v", markerName, listing.Files)
	}
	markerPath := filepath.Join(processDir, markerName)
	copyPath := filepath.Join(processDir, "zerg-fs-copy.txt")
	copyResult, err := rpc.Cp(fsCtx, &sliverpb.CpReq{
		Src: markerPath, Dst: copyPath,
		Request: &commonpb.Request{SessionID: session.ID, Timeout: int64(5 * time.Second)},
	})
	if err != nil || copyResult.GetResponse().GetErr() != "" || copyResult.GetBytesWritten() != int64(len("file-system-rpc")) {
		t.Fatalf("minimal core Cp failed: response=%+v err=%v stderr=%s", copyResult, err, stderr.String())
	}
	if copied, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(copied, []byte("file-system-rpc")) {
		t.Fatalf("minimal core Cp wrote %q: %v", copied, err)
	}
	movedPath := filepath.Join(processDir, "zerg-fs-moved.txt")
	moveResult, err := rpc.Mv(fsCtx, &sliverpb.MvReq{
		Src: copyPath, Dst: movedPath,
		Request: &commonpb.Request{SessionID: session.ID, Timeout: int64(5 * time.Second)},
	})
	if err != nil || moveResult.GetResponse().GetErr() != "" {
		t.Fatalf("minimal core Mv failed: response=%+v err=%v stderr=%s", moveResult, err, stderr.String())
	}
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("minimal core Mv left source at %q: %v", copyPath, err)
	}
	if moved, err := os.ReadFile(movedPath); err != nil || !bytes.Equal(moved, []byte("file-system-rpc")) {
		t.Fatalf("minimal core Mv wrote %q: %v", moved, err)
	}
	subdir := filepath.Join(processDir, "zerg-fs-subdir")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	changedDir, err := rpc.Cd(fsCtx, &sliverpb.CdReq{
		Path:    subdir,
		Request: &commonpb.Request{SessionID: session.ID, Timeout: int64(5 * time.Second)},
	})
	if err != nil || changedDir.GetResponse().GetErr() != "" {
		t.Fatalf("minimal core Cd failed: response=%+v err=%v stderr=%s", changedDir, err, stderr.String())
	}
	gotDir, gotErr = os.Stat(changedDir.GetPath())
	wantDir, wantErr = os.Stat(subdir)
	if gotErr != nil || wantErr != nil || !os.SameFile(gotDir, wantDir) {
		t.Fatalf("minimal core Cd = %q, want %q: gotErr=%v wantErr=%v", changedDir.GetPath(), subdir, gotErr, wantErr)
	}
	t.Logf("minimal core %s registered session %s and answered Ping; artifact SHA-256 %s",
		runtime.GOOS+"/"+runtime.GOARCH, session.ID, sha256Hex)
}

func zergTestProcessEnv(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	env := []string{"HOME=" + root, "TMPDIR=" + root, "TMP=" + root, "TEMP=" + root}
	keys := []string{"HOSTNAME", "USER"}
	if runtime.GOOS == "windows" {
		env = append(env, "USERPROFILE="+root)
		keys = []string{"SystemRoot", "WINDIR", "PATH", "COMPUTERNAME", "USERNAME"}
	}
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
