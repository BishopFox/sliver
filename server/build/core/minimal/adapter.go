// Package minimal installs a small, independent sliver-v1 core. Its Magefile
// builds a session implant with mTLS registration and Ping support.
package minimal

import (
	"bytes"
	"context"
	"crypto/hpke"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/implant/zerg"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/assets"
	buildcore "github.com/bishopfox/sliver/server/build/core"
	"github.com/bishopfox/sliver/server/build/core/magebuild"
	"github.com/bishopfox/sliver/server/build/core/workspace"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/generate"
	"github.com/bishopfox/sliver/server/gogo"
)

const (
	// SpecName names the installed minimal core specification.
	SpecName = "builtin/zerg"
	// ExecutorID identifies the installed minimal core executor.
	ExecutorID              = "zerg-rust-v3"
	maxMaterialBytes        = 16 << 20
	defaultReconnectSeconds = uint64(2)
	maxReconnectSeconds     = uint64(9223372036)
)

//go:embed magefiles/minimal/magefile.go
var mageFiles embed.FS

// Adapter implements the installed minimal core specification.
type Adapter struct {
	KeepWorkspace bool
}

type material struct {
	Name                     string `json:"name"`
	Mode                     string `json:"mode"`
	Endpoint                 string `json:"endpoint"`
	ReconnectSeconds         uint64 `json:"reconnectSeconds"`
	BeaconIntervalSeconds    uint64 `json:"beaconIntervalSeconds"`
	BeaconJitterSeconds      uint64 `json:"beaconJitterSeconds"`
	TargetOS                 string `json:"targetOS"`
	TargetArch               string `json:"targetArch"`
	PeerPrivateKey           string `json:"peerPrivateKey"`
	PeerPublicKey            string `json:"peerPublicKey"`
	PeerPublicKeyDigest      string `json:"peerPublicKeyDigest"`
	PeerPublicKeySignature   string `json:"peerPublicKeySignature"`
	HybridServerPublicKey    string `json:"hybridServerPublicKey"`
	KeyExchangeAuthSecret    string `json:"keyExchangeAuthSecret"`
	EnvelopeSigningSeed      string `json:"envelopeSigningSeed"`
	EnvelopePQSigningSeed    string `json:"envelopePQSigningSeed"`
	EnvelopeSigningPublicKey string `json:"envelopeSigningPublicKey"`
	EnvelopeSigningKeyID     string `json:"envelopeSigningKeyID"`
	EnvelopeServerPublicKey  string `json:"envelopeServerPublicKey"`
	EnvelopeSignatureSuite   uint32 `json:"envelopeSignatureSuite"`
	MtlsCACert               string `json:"mtlsCACert"`
	MtlsCert                 string `json:"mtlsCert"`
	MtlsKey                  string `json:"mtlsKey"`
}

type manifest struct {
	Version      int                  `json:"version"`
	RustConfig   magebuild.RustConfig `json:"rustConfig"`
	SourceDir    string               `json:"sourceDir"`
	BinDir       string               `json:"binDir"`
	MaterialPath string               `json:"materialPath"`
	OutputName   string               `json:"outputName"`
}

func init() {
	if err := buildcore.RegisterDefault(Adapter{}); err != nil {
		panic(err)
	}
}

// ExecutorID returns the ID of the minimal core executor.
func (Adapter) ExecutorID() string { return ExecutorID }

// WithWorkspaceRetention opts a local build into retaining its private
// workspace after the final artifact has been saved.
func (adapter Adapter) WithWorkspaceRetention(enabled bool) buildcore.Adapter {
	adapter.KeepWorkspace = enabled
	return adapter
}

// Binding returns the build source and target binding.
func (Adapter) Binding() buildcore.MageBinding {
	return buildcore.MageBinding{SourceMode: "copy", Magefile: "magefiles/minimal", Target: "Build"}
}

// Supports reports whether the adapter accepts the target and toolchain.
func (Adapter) Supports(target buildplan.Target, toolchain buildplan.Toolchain) bool {
	if !supportedRustToolchain(toolchain) {
		return false
	}
	_, available := ToolchainStatus(target)
	return available
}

func supportedRustToolchain(toolchain buildplan.Toolchain) bool {
	return toolchain.Driver == "rust" && len(toolchain.Requirements) == 2 &&
		toolchain.Requirements[0] == "cargo" && toolchain.Requirements[1] == "rustc"
}

// ToolchainStatus reports the installed native Rust toolchain for a supported
// target. A target is advertised only on a matching builder host.
func ToolchainStatus(target buildplan.Target) (string, bool) {
	triple := rustTarget(target)
	if triple == "" || target.OS != runtime.GOOS || target.Arch != runtime.GOARCH {
		return "", false
	}
	goPath := filepath.Join(gogo.GetGoRootDir(assets.GetRootAppDir()), "bin", goExecutable())
	goInfo, err := os.Stat(goPath)
	if err != nil || !bundledGoExecutable(goInfo.Mode(), runtime.GOOS) {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	config, identity, err := discoverRustBuildTools(ctx)
	if err != nil || config.Host != triple {
		return "", false
	}
	return identity, true
}

func bundledGoExecutable(mode os.FileMode, goos string) bool {
	// Windows does not report POSIX execute bits for regular files. The
	// platform-specific goExecutable name already requires a .exe there.
	return mode.IsRegular() && (goos == "windows" || mode.Perm()&0100 != 0)
}

func rustTarget(target buildplan.Target) string {
	switch target {
	case buildplan.Target{OS: "darwin", Arch: "arm64"}:
		return "aarch64-apple-darwin"
	case buildplan.Target{OS: "linux", Arch: "amd64"}:
		return "x86_64-unknown-linux-gnu"
	case buildplan.Target{OS: "linux", Arch: "arm64"}:
		return "aarch64-unknown-linux-gnu"
	case buildplan.Target{OS: "windows", Arch: "amd64"}:
		return "x86_64-pc-windows-msvc"
	default:
		return ""
	}
}

func discoverRustBuildTools(ctx context.Context) (magebuild.RustConfig, string, error) {
	config, err := magebuild.DiscoverRust(ctx)
	if err != nil {
		return magebuild.RustConfig{}, "", err
	}
	if !rustcMeetsMinimum(config.RustcVersion) {
		return magebuild.RustConfig{}, "", fmt.Errorf("rustc %q does not meet the minimal core's Rust 1.95.0 minimum", config.RustcVersion)
	}
	return config, fmt.Sprintf("rustc/%s cargo/%s %s",
		config.RustcVersion, config.CargoVersion, config.Host), nil
}

func rustcMeetsMinimum(version string) bool {
	release, suffix, hasSuffix := strings.Cut(version, "-")
	parts := strings.Split(release, ".")
	if len(parts) != 3 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return false
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil || patch < 0 || hasSuffix && suffix == "" {
		return false
	}
	return major > 1 || major == 1 && (minor > 95 || minor == 95 && !hasSuffix)
}

func goExecutable() string {
	if runtime.GOOS == "windows" {
		return "go.exe"
	}
	return "go"
}

func coreOutputName(target buildplan.Target, name string) string {
	if target.OS == "windows" && !strings.EqualFold(filepath.Ext(name), ".exe") {
		return name + ".exe"
	}
	return name
}

// PrepareRemote prepares the material needed for an assigned remote build.
func (Adapter) PrepareRemote(ctx context.Context, plan buildplan.Plan) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("missing context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePlan(plan); err != nil {
		return nil, err
	}
	endpoint := plan.Request.C2[0].Address
	serverCA, _, err := certs.GetCertificateAuthorityPEM(certs.MtlsServerCA)
	if err != nil {
		return nil, fmt.Errorf("get mTLS server CA: %w", err)
	}
	clientCert, clientKey, err := certs.MtlsC2ImplantGenerateECCCertificate(plan.Request.Name)
	if err != nil {
		return nil, fmt.Errorf("generate mTLS client certificate: %w", err)
	}
	peer, err := cryptography.RandomHybridKeyPair()
	if err != nil {
		return nil, fmt.Errorf("generate peer key: %w", err)
	}
	authSecret, err := generate.RandomBuildSecret()
	if err != nil {
		return nil, fmt.Errorf("generate key exchange authentication secret: %w", err)
	}
	signingSeed, err := generate.RandomBuildSecret()
	if err != nil {
		return nil, fmt.Errorf("generate envelope signing seed: %w", err)
	}
	pqSigningSeed, err := generate.RandomBuildSecret()
	if err != nil {
		return nil, fmt.Errorf("generate ML-DSA signing seed: %w", err)
	}
	signingKey, err := materialSigningKey(signingSeed, pqSigningSeed)
	if err != nil {
		return nil, err
	}
	signingID := signingKey.PublicKey().ID()
	serverPublicKey, err := cryptography.EnvelopeServerPublicKey()
	if err != nil {
		return nil, err
	}
	peerSignature, err := cryptography.EnvelopeServerSignPeerKey([]byte(peer.Public))
	if err != nil {
		return nil, err
	}
	peerDigest := sha256.Sum256([]byte(peer.Public))
	m := material{
		Name: plan.Request.Name, Mode: plan.Request.Mode,
		Endpoint: endpoint, ReconnectSeconds: reconnectSeconds(plan),
		BeaconIntervalSeconds: beaconIntervalSeconds(plan), BeaconJitterSeconds: beaconJitterSeconds(plan),
		TargetOS: plan.Request.Target.OS, TargetArch: plan.Request.Target.Arch,
		PeerPrivateKey:           peer.Private,
		PeerPublicKey:            peer.Public,
		PeerPublicKeyDigest:      hex.EncodeToString(peerDigest[:]),
		PeerPublicKeySignature:   peerSignature,
		HybridServerPublicKey:    cryptography.HybridServerKeyPair().Public,
		KeyExchangeAuthSecret:    authSecret,
		EnvelopeSigningSeed:      signingSeed,
		EnvelopePQSigningSeed:    pqSigningSeed,
		EnvelopeSigningPublicKey: base64.RawStdEncoding.EncodeToString(signingKey.PublicKey().Bytes()),
		EnvelopeSigningKeyID:     hex.EncodeToString(signingID[:]),
		EnvelopeServerPublicKey:  serverPublicKey,
		EnvelopeSignatureSuite:   signatures.SuiteEd25519MLDSA65,
		MtlsCACert:               string(serverCA), MtlsCert: string(clientCert), MtlsKey: string(clientKey),
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(encoded) > maxMaterialBytes {
		return nil, errors.New("core material exceeds size limit")
	}
	return encoded, nil
}

func validBuildSecret(encoded string) bool {
	secret, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
	return err == nil && len(secret) == 32
}

func materialSigningKey(edSeed, pqSeed string) (*signatures.PrivateKey, error) {
	ed, err := base64.RawStdEncoding.Strict().DecodeString(edSeed)
	if err != nil {
		return nil, err
	}
	defer clear(ed)
	pq, err := base64.RawStdEncoding.Strict().DecodeString(pqSeed)
	if err != nil {
		return nil, err
	}
	defer clear(pq)
	return signatures.NewPrivateKey(ed, pq)
}

func validEnvelopeSigningMaterial(m material) bool {
	if m.EnvelopeSignatureSuite != signatures.SuiteEd25519MLDSA65 {
		return false
	}
	private, err := materialSigningKey(m.EnvelopeSigningSeed, m.EnvelopePQSigningSeed)
	if err != nil {
		return false
	}
	public, err := base64.RawStdEncoding.Strict().DecodeString(m.EnvelopeSigningPublicKey)
	if err != nil || !bytes.Equal(public, private.PublicKey().Bytes()) {
		return false
	}
	id := private.PublicKey().ID()
	return m.EnvelopeSigningKeyID == hex.EncodeToString(id[:])
}

func validHybridPublicKey(encoded string) bool {
	public, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return false
	}
	_, err = hpke.MLKEM768X25519().NewPublicKey(public)
	return err == nil
}

func validPeerMaterial(m material) bool {
	public, err := base64.RawStdEncoding.Strict().DecodeString(m.PeerPublicKey)
	if err != nil {
		return false
	}
	private, err := base64.RawStdEncoding.Strict().DecodeString(m.PeerPrivateKey)
	if err != nil {
		return false
	}
	key, err := hpke.MLKEM768X25519().NewPrivateKey(private)
	if err != nil || !bytes.Equal(key.PublicKey().Bytes(), public) {
		return false
	}
	digest := sha256.Sum256([]byte(m.PeerPublicKey))
	if m.PeerPublicKeyDigest != hex.EncodeToString(digest[:]) {
		return false
	}
	encodedSigner, err := base64.RawStdEncoding.Strict().DecodeString(m.EnvelopeServerPublicKey)
	if err != nil {
		return false
	}
	signer, err := signatures.ParsePublicKey(encodedSigner)
	if err != nil {
		return false
	}
	signature, err := base64.RawStdEncoding.Strict().DecodeString(m.PeerPublicKeySignature)
	if err != nil {
		return false
	}
	verified, err := signatures.Verify(signature, signatures.RoleServer, signatures.PurposePeerKey, signer)
	return err == nil && bytes.Equal(verified, []byte(m.PeerPublicKey))
}

//nolint:gocyclo // All target, artifact, and material requirements are checked at the same validation boundary.
func validatePlan(plan buildplan.Plan) error {
	if len(plan.Steps) == 0 || plan.Steps[0].Kind != "core" || plan.Steps[0].Spec.Name != SpecName ||
		plan.Request.Core.Name != SpecName ||
		(plan.Request.Mode != "session" && plan.Request.Mode != "beacon") || plan.Request.Name == "" {
		return errors.New("plan is not a minimal sliver-v1 core")
	}
	if plan.Request.Mode == "session" && plan.Request.BeaconSettings != nil {
		return errors.New("session core cannot have beacon settings")
	}
	if settings := plan.Request.BeaconSettings; settings != nil {
		if settings.IntervalSeconds == 0 || settings.IntervalSeconds > maxReconnectSeconds ||
			settings.JitterSeconds > maxReconnectSeconds ||
			settings.IntervalSeconds > maxReconnectSeconds-settings.JitterSeconds {
			return errors.New("invalid minimal core beacon timing")
		}
	}
	core := plan.Steps[0]
	if core.Output.Target != plan.Request.Target || core.Output.Kind != "executable" ||
		core.Output.GoBuildMode != "" || len(core.Output.EntrySymbols) != 0 ||
		!supportedRustToolchain(core.Toolchain) {
		return errors.New("minimal core plan has an unsupported artifact or toolchain")
	}
	switch {
	case plan.Request.Target.OS == "darwin" && plan.Request.Target.Arch == "arm64" && core.Output.Container == "macho":
	case plan.Request.Target.OS == "linux" && (plan.Request.Target.Arch == "amd64" || plan.Request.Target.Arch == "arm64") && core.Output.Container == "elf":
	case plan.Request.Target.OS == "windows" && plan.Request.Target.Arch == "amd64" && core.Output.Container == "pe":
	default:
		return errors.New("minimal core plan has an unsupported target")
	}
	if len(plan.Request.C2) != 1 || plan.Request.C2[0].Protocol != "mtls" {
		return errors.New("minimal core requires exactly one mTLS C2 endpoint")
	}
	if settings := plan.Request.C2Settings; settings != nil {
		if settings.ConnectionStrategy != "sequential" || settings.ReconnectSeconds == 0 ||
			settings.ReconnectSeconds > maxReconnectSeconds || settings.PollTimeoutSeconds != 0 ||
			settings.MaxConnectionErrors != 0 || settings.HTTPC2Profile != "default" ||
			settings.WireguardKeyExchangePort != 0 || settings.WireguardTCPCommsPort != 0 {
			return errors.New("minimal core supports sequential mTLS reconnect only; reconnectSeconds must be positive, pollTimeoutSeconds and maxConnectionErrors must be zero, httpC2Profile must be default, and WireGuard ports must be unset")
		}
	}
	u, err := url.Parse(plan.Request.C2[0].Address)
	if err != nil || u.Scheme != "mtls" || u.Hostname() == "" || u.Port() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return errors.New("minimal core requires a concrete mtls://host:port endpoint")
	}
	return nil
}

func reconnectSeconds(plan buildplan.Plan) uint64 {
	if plan.Request.C2Settings == nil {
		return defaultReconnectSeconds
	}
	return plan.Request.C2Settings.ReconnectSeconds
}

func beaconIntervalSeconds(plan buildplan.Plan) uint64 {
	if plan.Request.Mode != "beacon" {
		return 0
	}
	if settings := plan.Request.BeaconSettings; settings != nil {
		return settings.IntervalSeconds
	}
	return 60
}

func beaconJitterSeconds(plan buildplan.Plan) uint64 {
	if settings := plan.Request.BeaconSettings; settings != nil {
		return settings.JitterSeconds
	}
	return 0
}

//nolint:gocyclo // Frozen-plan matching and cryptographic material validation use the same decoded record.
func parseMaterial(plan buildplan.Plan, raw []byte) (material, error) {
	if err := validatePlan(plan); err != nil {
		return material{}, err
	}
	if len(raw) == 0 || len(raw) > maxMaterialBytes {
		return material{}, errors.New("invalid core material size")
	}
	var m material
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return material{}, errors.New("invalid core material")
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return material{}, errors.New("trailing core material data")
	}
	if m.Name != plan.Request.Name || m.Mode != plan.Request.Mode ||
		m.Endpoint != plan.Request.C2[0].Address ||
		m.ReconnectSeconds != reconnectSeconds(plan) ||
		m.BeaconIntervalSeconds != beaconIntervalSeconds(plan) ||
		m.BeaconJitterSeconds != beaconJitterSeconds(plan) ||
		m.TargetOS != plan.Request.Target.OS || m.TargetArch != plan.Request.Target.Arch ||
		!validPeerMaterial(m) || !validHybridPublicKey(m.HybridServerPublicKey) ||
		!validBuildSecret(m.KeyExchangeAuthSecret) ||
		!validEnvelopeSigningMaterial(m) ||
		m.MtlsCert == "" || m.MtlsKey == "" || m.MtlsCACert == "" ||
		m.EnvelopeServerPublicKey == "" {
		return material{}, errors.New("core material does not match frozen plan")
	}
	return m, nil
}

// BuildRemote builds a core with the material supplied for a remote assignment.
func (adapter Adapter) BuildRemote(ctx context.Context, plan buildplan.Plan, raw []byte) (buildcore.Result, error) {
	return adapter.buildWithMaterial(ctx, plan, raw, false)
}

func (adapter Adapter) buildWithMaterial(ctx context.Context, plan buildplan.Plan, raw []byte, retain bool) (buildcore.Result, error) {
	if _, err := parseMaterial(plan, raw); err != nil {
		return buildcore.Result{}, err
	}
	copyMaterial := append([]byte(nil), raw...)
	defer clear(copyMaterial)
	mage := mageAdapter(func(context.Context, buildplan.Plan) ([]byte, error) {
		return append([]byte(nil), copyMaterial...), nil
	})
	mage.KeepWorkspace = retain
	return mage.Build(ctx, coreOnlyPlan(plan))
}

// BuildCore builds and validates the core artifact.
func (adapter Adapter) BuildCore(ctx context.Context, plan buildplan.Plan) (buildcore.Product, error) {
	raw, err := adapter.PrepareRemote(ctx, plan)
	if err != nil {
		return buildcore.Product{}, err
	}
	result, err := adapter.buildWithMaterial(ctx, plan, raw, adapter.KeepWorkspace)
	if err != nil {
		clear(raw)
		return buildcore.Product{}, err
	}
	saved := false
	return buildcore.Product{
		Result: result,
		SaveFinal: func(ctx context.Context, final buildplan.Artifact, name string, data []byte) (string, error) {
			id, err := adapter.CompleteRemote(ctx, plan, raw, final, name, data)
			if err == nil {
				saved = true
			}
			return id, err
		},
		Close: func() error {
			clear(raw)
			if !adapter.KeepWorkspace || saved || result.WorkspacePath == "" {
				return nil
			}
			output := filepath.Join(result.WorkspacePath, "bin", result.FileName)
			return workspace.RemoveOutputWorkspace(assets.GetRootAppDir(), plan.Request.Target.OS,
				plan.Request.Target.Arch, plan.Request.Name, output)
		},
	}, nil
}

// Build runs a direct local build and persists the artifact.
func (adapter Adapter) Build(ctx context.Context, plan buildplan.Plan) (result buildcore.Result, buildErr error) {
	if len(plan.Steps) != 1 || plan.Steps[0].Provider != "server" {
		return buildcore.Result{}, errors.New("direct minimal core build requires one step")
	}
	product, err := adapter.BuildCore(ctx, plan)
	if err != nil {
		return buildcore.Result{}, err
	}
	defer func() {
		if closeErr := product.Close(); closeErr != nil {
			buildErr = errors.Join(buildErr, closeErr)
			result = buildcore.Result{}
		}
	}()
	id, err := product.SaveFinal(ctx, plan.FinalArtifact, product.Result.FileName, product.Result.Data)
	if err != nil {
		return buildcore.Result{}, err
	}
	product.Result.BuildID = id
	return product.Result, nil
}

func coreOnlyPlan(plan buildplan.Plan) buildplan.Plan {
	only := plan
	only.Steps = []buildplan.Step{plan.Steps[0]}
	only.Steps[0].Provider = "server"
	only.FinalArtifact = only.Steps[0].Output
	return only
}

// CompleteRemote accepts the result of an assigned remote build.
func (Adapter) CompleteRemote(ctx context.Context, plan buildplan.Plan, raw []byte, final buildplan.Artifact, name string, data []byte) (string, error) {
	if ctx == nil {
		return "", errors.New("missing context")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m, err := parseMaterial(plan, raw)
	if err != nil {
		return "", err
	}
	if name == "" || filepath.Base(name) != name || len(data) == 0 || final.Target != plan.Request.Target {
		return "", errors.New("invalid final core artifact")
	}
	// The remote worker can validate the material's structure, but only the
	// assigning server can pin it to its current long-term identities.
	serverPublicKey, err := cryptography.EnvelopeServerPublicKey()
	if err != nil {
		return "", err
	}
	if m.HybridServerPublicKey != cryptography.HybridServerKeyPair().Public ||
		m.EnvelopeServerPublicKey != serverPublicKey {
		return "", errors.New("core material server identity mismatch")
	}
	appDir := assets.GetRootAppDir()
	staging, err := os.MkdirTemp(appDir, "minimal-save-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	path := filepath.Join(staging, "artifact")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return "", err
	}
	build := &clientpb.ImplantBuild{
		Name: m.Name, HybridServerPublicKey: m.HybridServerPublicKey,
		PeerPublicKey: m.PeerPublicKey, PeerPrivateKey: m.PeerPrivateKey,
		PeerPublicKeyDigest: m.PeerPublicKeyDigest, PeerPublicKeySignature: m.PeerPublicKeySignature,
		KeyExchangeAuthSecret: m.KeyExchangeAuthSecret, EnvelopeSigningSeed: m.EnvelopeSigningSeed,
		EnvelopePQSigningSeed:    m.EnvelopePQSigningSeed,
		EnvelopeSigningPublicKey: m.EnvelopeSigningPublicKey,
		EnvelopeSigningKeyID:     m.EnvelopeSigningKeyID,
		EnvelopeServerPublicKey:  m.EnvelopeServerPublicKey,
		EnvelopeSignatureSuite:   m.EnvelopeSignatureSuite,
		MtlsCACert:               m.MtlsCACert, MtlsCert: m.MtlsCert, MtlsKey: m.MtlsKey,
	}
	config := &clientpb.ImplantConfig{
		GOOS: m.TargetOS, GOARCH: m.TargetArch, Format: clientpb.OutputFormat_EXECUTABLE,
		IsBeacon:       m.Mode == "beacon",
		BeaconInterval: int64(m.BeaconIntervalSeconds) * int64(time.Second),
		BeaconJitter:   int64(m.BeaconJitterSeconds) * int64(time.Second),
		IncludeMTLS:    true, HTTPC2ConfigName: "default",
		ReconnectInterval: int64(time.Duration(m.ReconnectSeconds) * time.Second),
		C2:                []*clientpb.ImplantC2{{URL: m.Endpoint, Priority: 1}},
	}
	if err := generate.ImplantBuildSave(build, config, path); err != nil {
		return "", fmt.Errorf("save minimal core build: %w", err)
	}
	return build.ID, nil
}

func mageAdapter(prepare func(context.Context, buildplan.Plan) ([]byte, error)) buildcore.MageCoreAdapter {
	digest := mageDigest()
	appDir := assets.GetRootAppDir()
	goRoot := gogo.GetGoRootDir(appDir)
	identity := ""
	rustEnv := []string{"PATH=" + filepath.Join(goRoot, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if config, discoveredIdentity, err := discoverRustBuildTools(ctx); err == nil {
		rustEnv = config.Env()
		identity = discoveredIdentity
	}
	return buildcore.MageCoreAdapter{
		ID: ExecutorID, AppDir: appDir, BindingSpec: Adapter{}.Binding(),
		Source: zerg.Source(), Magefiles: mageFiles, BundleDigest: digest,
		GoCmd:       filepath.Join(goRoot, "bin", goExecutable()),
		Env:         rustEnv,
		ToolchainID: identity,
		Available:   Adapter{}.Supports, Prepare: prepare,
		Manifest: func(ctx context.Context, plan buildplan.Plan, work *workspace.Workspace, materialPath string) ([]byte, error) {
			return writeManifest(ctx, plan, work, materialPath, identity)
		},
	}
}

func mageDigest() string {
	data, err := mageFiles.ReadFile("magefiles/minimal/magefile.go")
	if err != nil {
		panic(err)
	}
	h := sha256.New()
	_, _ = io.WriteString(h, "magefile.go")
	_, _ = h.Write([]byte{0})
	_ = binary.Write(h, binary.LittleEndian, int64(len(data)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(data)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeManifest(ctx context.Context, plan buildplan.Plan, work *workspace.Workspace, materialPath, expectedIdentity string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if materialPath == "" {
		return nil, errors.New("missing private core material")
	}
	config, identity, err := discoverRustBuildTools(ctx)
	if err != nil {
		return nil, fmt.Errorf("discover installed Rust build tools: %w", err)
	}
	if want := rustTarget(plan.Request.Target); want == "" || config.Host != want {
		return nil, fmt.Errorf("installed Rust host %q does not match build target", config.Host)
	}
	if planned := plan.Steps[0].Toolchain.Identity; planned != "" && planned != identity {
		return nil, errors.New("installed Rust toolchain changed after planning")
	}
	if expectedIdentity != "" && expectedIdentity != identity {
		return nil, errors.New("installed Rust toolchain changed before execution")
	}
	if err := stageVendor(work.SourceDir); err != nil {
		return nil, fmt.Errorf("stage Cargo dependencies: %w", err)
	}
	m := manifest{
		Version: 1, RustConfig: config,
		SourceDir: work.SourceDir, BinDir: work.BinDir, MaterialPath: materialPath,
		OutputName: coreOutputName(plan.Request.Target, plan.Request.Name),
	}
	return json.Marshal(m)
}
