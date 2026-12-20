package minimal

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/implant/zerg"
	"github.com/bishopfox/sliver/server/assets"
	buildcatalog "github.com/bishopfox/sliver/server/build/catalog"
	"github.com/bishopfox/sliver/server/build/core/magebuild"
	"github.com/bishopfox/sliver/server/build/core/workspace"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
	buildprofile "github.com/bishopfox/sliver/server/build/profile"
	serverCrypto "github.com/bishopfox/sliver/server/cryptography"
)

func TestInstalledSpecAndMageBinding(t *testing.T) {
	catalog, err := buildcatalog.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := catalog.Get(buildcatalog.Reference{Name: SpecName})
	if err != nil {
		t.Fatal(err)
	}
	checkInstalledMageBinding(t, spec)
	for _, capability := range spec.Core.Capabilities {
		toolchain := buildplan.Toolchain{
			Driver: capability.Toolchain.Driver, Requirements: capability.Toolchain.Requirements,
		}
		if !supportedRustToolchain(toolchain) || capability.Output.Artifact.GoBuildMode != "" {
			t.Fatalf("capability requires an unexpected toolchain or Go build mode: %+v", capability)
		}
	}
}

func checkInstalledMageBinding(t *testing.T, spec buildcatalog.Snapshot) {
	t.Helper()
	if !spec.Available || spec.Core == nil || spec.Core.Executor.ID != ExecutorID ||
		spec.Core.Source == nil || spec.Core.Builder == nil ||
		spec.Core.Source.Mode != (Adapter{}).Binding().SourceMode ||
		spec.Core.Builder.Magefile != (Adapter{}).Binding().Magefile ||
		spec.Core.Builder.Target != (Adapter{}).Binding().Target ||
		len(spec.Core.Runtime.Commands) != 10 || spec.Core.Runtime.Commands[0] != "MsgPing" ||
		spec.Reference.Version != "3.0.0" ||
		len(spec.Core.Capabilities) != 6 {
		t.Fatalf("installed minimal core binding differs from pinned spec: %+v", spec.Core)
	}
}

func TestRustTargetAndOutputName(t *testing.T) {
	for _, test := range []struct {
		target buildplan.Target
		triple string
		name   string
	}{
		{buildplan.Target{OS: "darwin", Arch: "arm64"}, "aarch64-apple-darwin", "zerg"},
		{buildplan.Target{OS: "linux", Arch: "amd64"}, "x86_64-unknown-linux-gnu", "zerg"},
		{buildplan.Target{OS: "linux", Arch: "arm64"}, "aarch64-unknown-linux-gnu", "zerg"},
		{buildplan.Target{OS: "windows", Arch: "amd64"}, "x86_64-pc-windows-msvc", "zerg.exe"},
	} {
		if got := rustTarget(test.target); got != test.triple {
			t.Errorf("Rust target for %+v = %q, want %q", test.target, got, test.triple)
		}
		if got := coreOutputName(test.target, "zerg"); got != test.name {
			t.Errorf("output name for %+v = %q, want %q", test.target, got, test.name)
		}
	}
	if got := coreOutputName(buildplan.Target{OS: "windows", Arch: "amd64"}, "zerg.EXE"); got != "zerg.EXE" {
		t.Fatalf("Windows executable suffix duplicated: %q", got)
	}
}

func TestBundledGoExecutable(t *testing.T) {
	for _, test := range []struct {
		name string
		mode os.FileMode
		goos string
		want bool
	}{
		{name: "Windows regular file without execute bits", mode: 0666, goos: "windows", want: true},
		{name: "Unix regular file without execute bits", mode: 0644, goos: "linux"},
		{name: "Unix executable regular file", mode: 0755, goos: "linux", want: true},
		{name: "directory on Windows", mode: os.ModeDir | 0755, goos: "windows"},
		{name: "directory on Unix", mode: os.ModeDir | 0755, goos: "darwin"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := bundledGoExecutable(test.mode, test.goos); got != test.want {
				t.Fatalf("bundledGoExecutable(%#o, %q) = %t, want %t", test.mode, test.goos, got, test.want)
			}
		})
	}
}

// TestWindowsZergMageBuildLongPath checks that a native build succeeds with a
// realistic implant name despite Cargo's nested MSVC linker input paths.
// Placeholder material keeps generated credentials out of the test log.
func TestWindowsZergMageBuildLongPath(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" || os.Getenv("SLIVER_REQUIRE_RUST_TEST") != "1" {
		t.Skip("requires the Windows/amd64 Rust CI worker")
	}
	assets.Setup(false, false)
	plan := fixturePlan()
	plan.Request.Name = fmt.Sprintf("zerg-windows-amd64-session-%d", time.Now().UnixNano())
	plan.Request.Target = buildplan.Target{OS: "windows", Arch: "amd64"}
	plan.Steps[0].Output = buildplan.Artifact{Kind: "executable", Container: "pe", Target: plan.Request.Target}
	plan.FinalArtifact = plan.Steps[0].Output
	mage := mageAdapter(func(context.Context, buildplan.Plan) ([]byte, error) {
		return []byte("{}"), nil
	})
	mage.Stderr = t.Output()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	result, err := mage.Build(ctx, plan)
	if err != nil {
		t.Fatalf("native Windows Zerg Mage build: %v", err)
	}
	if len(result.Data) == 0 {
		t.Fatal("native Windows Zerg Mage build returned an empty executable")
	}
}

func TestInstalledMageDigestAndLiteralSource(t *testing.T) {
	work, err := workspace.New(t.TempDir(), "linux", "amd64", "minimal-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := work.Remove(); err != nil {
			t.Errorf("remove workspace: %v", err)
		}
	})
	adapter := mageAdapter(nil)
	if err := work.CopySource(adapter.Source); err != nil {
		t.Fatal(err)
	}
	if err := work.CopyMagefiles(adapter.Magefiles); err != nil {
		t.Fatal(err)
	}
	digest, err := magebuild.DigestBundle(filepath.Join(work.MagefilesDir, "magefiles", "minimal"))
	if err != nil {
		t.Fatal(err)
	}
	if digest != adapter.BundleDigest {
		t.Fatalf("staged Magefile digest %q differs from installed %q", digest, adapter.BundleDigest)
	}
	staged, err := os.ReadFile(filepath.Join(work.SourceDir, "src", "main.rs"))
	if err != nil {
		t.Fatal(err)
	}
	original, err := fs.ReadFile(zerg.Source(), "src/main.rs")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(staged, original) || !bytes.Contains(staged, []byte("include_str!")) {
		t.Fatal("source was interpreted or changed while copying")
	}
	if _, err := os.Stat(filepath.Join(work.SourceDir, "Cargo.toml")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work.SourceDir, ".cargo", "config.toml")); err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddedCargoDependenciesStage(t *testing.T) {
	lock, err := fs.ReadFile(zerg.Source(), "Cargo.lock")
	if err != nil {
		t.Fatal(err)
	}
	for _, dependency := range []string{"aws-lc-rs", "aws-lc-sys", "ring", "cc", "cmake"} {
		if bytes.Contains(lock, []byte("name = \""+dependency+"\"")) {
			t.Errorf("native crypto/build dependency %q is locked", dependency)
		}
	}
	source := t.TempDir()
	if err := stageVendor(source); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"vendor/yamux-0.14.1/.cargo-checksum.json",
		"vendor/purecrypto-0.10.6/.cargo-checksum.json",
	} {
		if _, err := os.Stat(filepath.Join(source, filepath.FromSlash(name))); err != nil {
			t.Fatalf("missing staged Cargo dependency %s: %v", name, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(source, "vendor"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		for _, dependency := range []string{"aws-lc-rs", "aws-lc-sys", "ring", "cc", "cmake"} {
			if strings.HasPrefix(entry.Name(), dependency+"-") {
				t.Errorf("native crypto/build dependency %q is staged", entry.Name())
			}
		}
	}
}

func TestVendorEntryPath(t *testing.T) {
	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{name: "vendor directory", path: "vendor/", want: "vendor"},
		{name: "nested file", path: "vendor/example/README", want: "vendor/example/README"},
		{name: "outside vendor namespace", path: "other/README"},
		{name: "noncanonical path", path: "vendor/./README"},
		{name: "native separator", path: `vendor/example\README`},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := vendorEntryPath(test.path)
			if test.want == "" {
				if err == nil {
					t.Fatalf("vendorEntryPath(%q) accepted an invalid path: %q", test.path, got)
				}
				return
			}
			if err != nil || got != filepath.FromSlash(test.want) {
				t.Fatalf("vendorEntryPath(%q) = %q, %v, want %q", test.path, got, err, test.want)
			}
		})
	}
}

func TestVendorEntryRejectsSymlinkOutsideWorkspace(t *testing.T) {
	source := t.TempDir()
	outside := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "vendor"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(source, "vendor", "redirect")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Errorf("close workspace root: %v", err)
		}
	})
	content := []byte("unexpected write")
	header := &tar.Header{Name: "vendor/redirect/README", Typeflag: tar.TypeReg, Size: int64(len(content))}
	_, err = stageVendorEntry(root, bytes.NewReader(content), header, filepath.FromSlash(header.Name), int64(len(content)))
	if err == nil {
		t.Fatal("archive entry followed a symlink outside the workspace")
	}
	if _, err := os.Stat(filepath.Join(outside, "README")); !os.IsNotExist(err) {
		t.Fatalf("outside workspace was modified: %v", err)
	}
}

func TestRustcMeetsMinimum(t *testing.T) {
	for _, test := range []struct {
		version string
		allowed bool
	}{
		{"1.94.9", false},
		{"1.95.0-beta.1", false},
		{"1.95.0", true},
		{"1.100.1", true},
		{"1.100.1-nightly", true},
		{"invalid", false},
	} {
		t.Run(test.version, func(t *testing.T) {
			if got := rustcMeetsMinimum(test.version); got != test.allowed {
				t.Fatalf("rustc %q allowed = %t, want %t", test.version, got, test.allowed)
			}
		})
	}
}

func fillValidMaterialCrypto(t *testing.T, m *material) {
	t.Helper()
	peer, err := serverCrypto.RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	server, err := serverCrypto.RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	private, err := signatures.NewPrivateKey(bytes.Repeat([]byte{0x51}, 32), bytes.Repeat([]byte{0x61}, 32))
	if err != nil {
		t.Fatal(err)
	}
	peerSignature, err := private.Sign(signatures.RoleServer, signatures.PurposePeerKey, []byte(peer.Public))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(peer.Public))
	signingSeed := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	m.PeerPrivateKey = peer.Private
	m.PeerPublicKey = peer.Public
	m.PeerPublicKeyDigest = hex.EncodeToString(digest[:])
	m.PeerPublicKeySignature = base64.RawStdEncoding.EncodeToString(peerSignature)
	m.HybridServerPublicKey = server.Public
	m.KeyExchangeAuthSecret = base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	m.EnvelopeSigningSeed = signingSeed
	m.EnvelopePQSigningSeed = base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x33}, 32))
	implantSigner, err := materialSigningKey(m.EnvelopeSigningSeed, m.EnvelopePQSigningSeed)
	if err != nil {
		t.Fatal(err)
	}
	id := implantSigner.PublicKey().ID()
	m.EnvelopeSigningKeyID = hex.EncodeToString(id[:])
	m.EnvelopeSigningPublicKey = base64.RawStdEncoding.EncodeToString(implantSigner.PublicKey().Bytes())
	m.EnvelopeServerPublicKey = base64.RawStdEncoding.EncodeToString(private.PublicKey().Bytes())
	m.EnvelopeSignatureSuite = signatures.SuiteEd25519MLDSA65
}

func TestMaterialMustMatchFrozenPlan(t *testing.T) {
	plan := fixturePlan()
	m := material{
		Name: plan.Request.Name, Mode: plan.Request.Mode, Endpoint: plan.Request.C2[0].Address,
		ReconnectSeconds: reconnectSeconds(plan),
		TargetOS:         plan.Request.Target.OS, TargetArch: plan.Request.Target.Arch,
		MtlsCert: "cert", MtlsKey: "key", MtlsCACert: "ca",
	}
	fillValidMaterialCrypto(t, &m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseMaterial(plan, raw); err != nil {
		t.Fatalf("valid material rejected: %v", err)
	}
	changed := plan
	changed.Request.C2 = []buildplan.Endpoint{{Protocol: "mtls", Address: "mtls://127.0.0.1:4444"}}
	if _, err := parseMaterial(changed, raw); err == nil {
		t.Fatal("material for another endpoint accepted")
	}
	tampered := m
	tampered.EnvelopeSigningKeyID = "0000000000000000"
	tamperedRaw, err := json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseMaterial(plan, tamperedRaw); err == nil {
		t.Fatal("material with a mismatched signing key ID accepted")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*material)
	}{
		{"missing server hybrid key", func(m *material) { m.HybridServerPublicKey = "" }},
		{"invalid server hybrid key", func(m *material) { m.HybridServerPublicKey = "not-base64" }},
		{"wrong peer private key", func(m *material) { m.PeerPrivateKey = m.PeerPublicKey }},
		{"wrong peer digest", func(m *material) { m.PeerPublicKeyDigest = strings.Repeat("0", 64) }},
		{"wrong peer signature", func(m *material) { m.PeerPublicKeySignature = "invalid" }},
		{"short authentication secret", func(m *material) { m.KeyExchangeAuthSecret = base64.RawStdEncoding.EncodeToString([]byte("short")) }},
		{"invalid signing seed", func(m *material) { m.EnvelopeSigningSeed = "not-base64" }},
		{"invalid PQ signing seed", func(m *material) { m.EnvelopePQSigningSeed = "not-base64" }},
		{"wrong signing public key", func(m *material) { m.EnvelopeSigningPublicKey = m.EnvelopeServerPublicKey }},
		{"missing signature suite", func(m *material) { m.EnvelopeSignatureSuite = 0 }},
		{"unsupported signature suite", func(m *material) { m.EnvelopeSignatureSuite = 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modified := m
			tc.mutate(&modified)
			raw, err := json.Marshal(modified)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseMaterial(plan, raw); err == nil {
				t.Fatal("invalid key-exchange material accepted")
			}
		})
	}
	if _, err := (Adapter{}).BuildRemote(context.Background(), changed, raw); err == nil {
		t.Fatal("remote worker accepted material for another plan")
	}
	changed = plan
	changed.Steps = append([]buildplan.Step(nil), plan.Steps...)
	changed.Steps[0].Output.Kind = "shellcode"
	if _, err := parseMaterial(changed, raw); err == nil {
		t.Fatal("unsupported final core type accepted")
	}
	changed = plan
	changed.Request.C2Settings = &buildplan.C2Settings{
		ConnectionStrategy: "sequential", ReconnectSeconds: 5, HTTPC2Profile: "default",
	}
	if _, err := parseMaterial(changed, raw); err == nil {
		t.Fatal("material for another reconnect interval accepted")
	}
	m.ReconnectSeconds = 5
	authored, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseMaterial(changed, authored); err != nil {
		t.Fatalf("material for an authored reconnect interval rejected: %v", err)
	}
}

func TestCompleteRemoteRejectsSubstitutedServerIdentity(t *testing.T) {
	plan := fixturePlan()
	base := material{
		Name: plan.Request.Name, Mode: plan.Request.Mode, Endpoint: plan.Request.C2[0].Address,
		ReconnectSeconds: reconnectSeconds(plan),
		TargetOS:         plan.Request.Target.OS, TargetArch: plan.Request.Target.Arch,
		MtlsCert: "cert", MtlsKey: "key", MtlsCACert: "ca",
	}
	fillValidMaterialCrypto(t, &base)
	for _, tc := range []struct {
		name   string
		mutate func(*material)
	}{
		{"hybrid server key", func(m *material) {
			var err error
			m.EnvelopeServerPublicKey, err = serverCrypto.EnvelopeServerPublicKey()
			if err != nil {
				t.Fatal(err)
			}
			m.PeerPublicKeySignature, err = serverCrypto.EnvelopeServerSignPeerKey([]byte(m.PeerPublicKey))
			if err != nil {
				t.Fatal(err)
			}
		}},
		{"envelope server key", func(m *material) {
			m.HybridServerPublicKey = serverCrypto.HybridServerKeyPair().Public
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := base
			tc.mutate(&m)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseMaterial(plan, raw); err != nil {
				t.Fatalf("substituted but well-formed material did not reach pinning check: %v", err)
			}
			if _, err := (Adapter{}).CompleteRemote(context.Background(), plan, raw, plan.FinalArtifact, "zerg", []byte("artifact")); err == nil || err.Error() != "core material server identity mismatch" {
				t.Fatalf("substituted server identity was not rejected at completion: %v", err)
			}
		})
	}
}

func TestBeaconMaterialMustMatchFrozenPlan(t *testing.T) {
	plan := fixturePlan()
	plan.Request.Mode = "beacon"
	plan.Request.BeaconSettings = &buildplan.BeaconSettings{IntervalSeconds: 13, JitterSeconds: 4}
	if err := validatePlan(plan); err != nil {
		t.Fatalf("valid beacon plan rejected: %v", err)
	}
	m := material{
		Name: plan.Request.Name, Mode: plan.Request.Mode,
		Endpoint: plan.Request.C2[0].Address, ReconnectSeconds: reconnectSeconds(plan),
		BeaconIntervalSeconds: 13, BeaconJitterSeconds: 4,
		TargetOS: plan.Request.Target.OS, TargetArch: plan.Request.Target.Arch,
		MtlsCert: "cert", MtlsKey: "key", MtlsCACert: "ca",
	}
	fillValidMaterialCrypto(t, &m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseMaterial(plan, raw); err != nil {
		t.Fatalf("valid beacon material rejected: %v", err)
	}
	for _, changed := range []struct {
		name   string
		mutate func(*material)
	}{
		{"session mode", func(m *material) { m.Mode = "session" }},
		{"interval", func(m *material) { m.BeaconIntervalSeconds++ }},
		{"jitter", func(m *material) { m.BeaconJitterSeconds++ }},
	} {
		t.Run(changed.name, func(t *testing.T) {
			modified := m
			changed.mutate(&modified)
			tampered, err := json.Marshal(modified)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseMaterial(plan, tampered); err == nil {
				t.Fatal("material inconsistent with the frozen beacon plan was accepted")
			}
		})
	}
	plan.Request.BeaconSettings.IntervalSeconds = maxReconnectSeconds + 1
	if err := validatePlan(plan); err == nil {
		t.Fatal("beacon interval overflowing nanoseconds was accepted")
	}
	plan.Request.BeaconSettings.IntervalSeconds = maxReconnectSeconds - 1
	plan.Request.BeaconSettings.JitterSeconds = 2
	if err := validatePlan(plan); err == nil {
		t.Fatal("beacon interval plus jitter overflowing nanoseconds was accepted")
	}
}

func TestMinimalC2SettingsContract(t *testing.T) {
	plan := fixturePlan()
	if err := validatePlan(plan); err != nil {
		t.Fatalf("legacy request rejected: %v", err)
	}
	if got := reconnectSeconds(plan); got != 2 {
		t.Fatalf("legacy reconnect = %d, want 2", got)
	}
	settings := buildplan.C2Settings{ConnectionStrategy: "sequential", ReconnectSeconds: 5, HTTPC2Profile: "default"}
	plan.Request.C2Settings = &settings
	if err := validatePlan(plan); err != nil {
		t.Fatalf("authored minimal C2 settings rejected: %v", err)
	}
	if got := reconnectSeconds(plan); got != 5 {
		t.Fatalf("authored reconnect = %d, want 5", got)
	}
	for _, tc := range []struct {
		name   string
		change func(*buildplan.C2Settings)
	}{
		{"random strategy", func(s *buildplan.C2Settings) { s.ConnectionStrategy = "random" }},
		{"zero reconnect", func(s *buildplan.C2Settings) { s.ReconnectSeconds = 0 }},
		{"overflow reconnect", func(s *buildplan.C2Settings) { s.ReconnectSeconds = maxReconnectSeconds + 1 }},
		{"poll timeout", func(s *buildplan.C2Settings) { s.PollTimeoutSeconds = 1 }},
		{"max errors", func(s *buildplan.C2Settings) { s.MaxConnectionErrors = 1 }},
		{"HTTP C2 profile", func(s *buildplan.C2Settings) { s.HTTPC2Profile = "custom" }},
		{"WireGuard key exchange", func(s *buildplan.C2Settings) { s.WireguardKeyExchangePort = 53 }},
		{"WireGuard TCP", func(s *buildplan.C2Settings) { s.WireguardTCPCommsPort = 53 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unsupported := settings
			tc.change(&unsupported)
			plan.Request.C2Settings = &unsupported
			if err := validatePlan(plan); err == nil {
				t.Fatal("unsupported C2 settings accepted")
			}
		})
	}
}

func TestAuthoredMinimalProfilePlans(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "build-pipeline", "examples", "profile-zerg.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := buildprofile.Parse(raw)
	if err != nil {
		t.Fatalf("parse minimal profile: %v", err)
	}
	catalog, err := buildcatalog.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	planner := buildplan.NewPlanner(catalog, func(provider string, spec buildcatalog.Snapshot, _ buildplan.Target, toolchain buildplan.Toolchain) bool {
		return provider == "server" && spec.Reference.Name == SpecName && toolchain.Driver == "rust"
	})
	plan, err := planner.Plan(context.Background(), profile.Request("minimal-profile-test"))
	if err != nil {
		t.Fatalf("plan minimal profile: %v", err)
	}
	if err := validatePlan(plan); err != nil {
		t.Fatalf("minimal adapter rejected authored profile: %v", err)
	}
	if got := reconnectSeconds(plan); got != 5 {
		t.Fatalf("profile reconnect = %d, want 5", got)
	}
}

func TestAuthoredMinimalBeaconProfilePlans(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "build-pipeline", "examples", "profile-zerg-beacon.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := buildprofile.Parse(raw)
	if err != nil {
		t.Fatalf("parse Zerg beacon profile: %v", err)
	}
	catalog, err := buildcatalog.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	planner := buildplan.NewPlanner(catalog, func(provider string, spec buildcatalog.Snapshot, _ buildplan.Target, toolchain buildplan.Toolchain) bool {
		return provider == "server" && spec.Reference.Name == SpecName && toolchain.Driver == "rust"
	})
	plan, err := planner.Plan(context.Background(), profile.Request("minimal-beacon-profile-test"))
	if err != nil {
		t.Fatalf("plan Zerg beacon profile: %v", err)
	}
	if err := validatePlan(plan); err != nil {
		t.Fatalf("minimal adapter rejected beacon profile: %v", err)
	}
	if plan.Request.Mode != "beacon" || beaconIntervalSeconds(plan) != 60 || beaconJitterSeconds(plan) != 10 {
		t.Fatalf("planned beacon mode or timing was lost: %+v", plan.Request)
	}
}

func fixturePlan() buildplan.Plan {
	target := buildplan.Target{OS: "linux", Arch: "amd64"}
	output := buildplan.Artifact{Kind: "executable", Container: "elf", Target: target}
	return buildplan.Plan{
		Request: buildplan.Request{
			Name: "minimal-test", Target: target, Mode: "session",
			Core: buildplan.Reference{Name: SpecName},
			C2:   []buildplan.Endpoint{{Protocol: "mtls", Address: "mtls://127.0.0.1:4433"}},
		},
		Steps: []buildplan.Step{{Kind: "core", Spec: buildplan.Reference{Name: SpecName},
			Provider: "server", Output: output,
			Toolchain: buildplan.Toolchain{Driver: "rust", Requirements: []string{"cargo", "rustc"}}}},
		FinalArtifact: output,
	}
}
