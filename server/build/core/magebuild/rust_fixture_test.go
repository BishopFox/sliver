package magebuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/server/build/core/artifactaccept"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
)

func TestNativeRustMageBuild(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cfg, err := DiscoverRust(ctx)
	if err != nil {
		if os.Getenv("SLIVER_REQUIRE_RUST_TEST") != "1" {
			t.Skipf("optional native Rust toolchain unavailable: %v", err)
		}
		t.Fatal(err)
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	bin := filepath.Join(work, "bin")
	inputs := filepath.Join(work, "inputs")
	source := filepath.Join(work, "src")
	for _, dir := range []string{bin, inputs} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(source, os.DirFS(filepath.Join("testdata", "rust-ping", "crate"))); err != nil {
		t.Fatal(err)
	}
	manifest := RustManifest{
		Version: 1, RustConfig: cfg, SourceDir: source,
		Destination: filepath.Join(bin, executableName("local-ping")),
		ResultPath:  filepath.Join(bin, "result.json"),
	}
	manifestPath := filepath.Join(inputs, "build.json")
	writeRustManifest(t, manifestPath, manifest)
	bundle := filepath.Join("testdata", "rust-ping", "magefile")
	digest, err := DigestBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	runner := Runner{RootDir: root}
	invocation := Invocation{
		BundleDir: bundle, BundleDigest: digest, WorkDir: work,
		ManifestPath: manifestPath, Target: "build", Env: cfg.Env(), Stderr: &stderr,
	}
	if err := runner.Run(ctx, invocation); err != nil {
		t.Fatalf("Mage Rust build: %v\n%s", err, stderr.String())
	}
	if !t.Run("artifact acceptance", func(t *testing.T) { checkRustArtifact(t, manifest) }) {
		return
	}
	checkRustPing(ctx, t, manifest)

	staleRelease, wrongHost := cfg, cfg
	staleRelease.RustcVersion = "stale-fixture-version"
	wrongHost.Host = "unavailable-fixture-target"
	for _, tc := range []struct {
		name, diagnostic string
		config           RustConfig
	}{
		{"stale rustc", "expected " + staleRelease.RustcVersion, staleRelease},
		{"wrong host", "expected " + cfg.CargoVersion + " on " + wrongHost.Host, wrongHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejected := manifest
			rejected.RustConfig = tc.config
			rejected.Destination = filepath.Join(bin, executableName("rejected-ping"))
			rejected.ResultPath = filepath.Join(bin, "rejected-result.json")
			writeRustManifest(t, manifestPath, rejected)
			stderr.Reset()
			if err := runner.Run(ctx, invocation); err == nil || !strings.Contains(stderr.String(), tc.diagnostic) {
				t.Fatalf("expected compiler identity failure %q, got %v\n%s", tc.diagnostic, err, stderr.String())
			}
			for _, path := range []string{rejected.Destination, rejected.ResultPath} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected %s to be absent after rejected build, got %v", path, err)
				}
			}
		})
	}
}

func checkRustArtifact(t *testing.T, manifest RustManifest) {
	t.Helper()
	cpu, _, _ := strings.Cut(manifest.RustConfig.Host, "-")
	arch := map[string]string{"aarch64": "arm64", "x86_64": "amd64", "i686": "386", "i586": "386"}[cpu]
	container := map[string]string{"linux": "elf", "darwin": "macho", "windows": "pe"}[runtime.GOOS]
	if arch == "" || container == "" || (container == "macho" && arch == "386") {
		t.Skipf("artifact acceptance does not support host %s", manifest.RustConfig.Host)
	}
	expected := buildplan.Artifact{
		Kind: "executable", Container: container, Target: buildplan.Target{OS: runtime.GOOS, Arch: arch},
	}
	accepted, info, err := artifactaccept.Accept(filepath.Dir(manifest.ResultPath), expected)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(manifest.Destination)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(file)
	if !bytes.Equal(accepted, file) || info.Name != filepath.Base(manifest.Destination) ||
		info.Size != int64(len(file)) || info.SHA256 != hex.EncodeToString(hash[:]) {
		t.Fatalf("unexpected accepted artifact for %s: %+v", manifest.Destination, info)
	}
	t.Logf("accepted %s/%s %s %s (%d bytes, sha256 %s)", runtime.GOOS, arch, container, info.Name, info.Size, info.SHA256)
}

func writeRustManifest(t *testing.T, path string, manifest RustManifest) {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func checkRustPing(ctx context.Context, t *testing.T, manifest RustManifest) {
	t.Helper()
	data, err := os.ReadFile(manifest.ResultPath)
	if err != nil {
		t.Fatal(err)
	}
	var got Result
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(manifest.Destination)
	if got != (Result{Primary: name, DisplayName: name}) {
		t.Fatalf("unexpected result for %s: %+v", name, got)
	}
	output, err := exec.CommandContext(ctx, manifest.Destination, "ping").CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "pong" {
		t.Fatalf("rust-ping ping: %v, output %q", err, output)
	}
	t.Logf("cargo %s, rustc %s, host %s: %s ping -> %s", manifest.RustConfig.CargoVersion,
		manifest.RustConfig.RustcVersion, manifest.RustConfig.Host, name, strings.TrimSpace(string(output)))
	output, err = exec.CommandContext(ctx, manifest.Destination, "other").CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 || strings.TrimSpace(string(output)) != "usage: rust-ping ping" {
		t.Fatalf("rust-ping other: %v, output %q", err, output)
	}
}
