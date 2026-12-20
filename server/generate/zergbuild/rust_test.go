//go:build sliver_generate

package zergbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/implant/zerg"
	"github.com/bishopfox/sliver/server/build/core/magebuild"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
)

// TestZergRustUnitTests runs the crate's protocol and filesystem tests inside
// the repository's required Go test runner, using the pinned Cargo vendor set.
func TestZergRustUnitTests(t *testing.T) {
	var triple string
	switch (buildplan.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}) {
	case buildplan.Target{OS: "darwin", Arch: "arm64"}:
		triple = "aarch64-apple-darwin"
	case buildplan.Target{OS: "linux", Arch: "amd64"}:
		triple = "x86_64-unknown-linux-gnu"
	case buildplan.Target{OS: "linux", Arch: "arm64"}:
		triple = "aarch64-unknown-linux-gnu"
	case buildplan.Target{OS: "windows", Arch: "amd64"}:
		triple = "x86_64-pc-windows-msvc"
	default:
		t.Skipf("Zerg has no native %s/%s target", runtime.GOOS, runtime.GOARCH)
	}
	config, err := magebuild.DiscoverRust(t.Context())
	if err != nil {
		requireOrSkipRust(t, err)
	}
	if config.Host != triple {
		requireOrSkipRust(t, fmt.Errorf("Rust host %q does not match Zerg target %q", config.Host, triple))
	}
	crateDir := filepath.Join(t.TempDir(), "crate")
	if err := os.CopyFS(crateDir, zerg.Source()); err != nil {
		t.Fatalf("stage embedded Zerg source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(crateDir, "config.json"), []byte("{}"), 0600); err != nil {
		t.Fatalf("stage compile-time Zerg config: %v", err)
	}
	stageZergVendor(t, crateDir)
	fixturePath, verifyRustSignature := prepareSignatureInterop(t, crateDir)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, config.Cargo,
		"--config", filepath.Join(crateDir, ".cargo", "config.toml"),
		"test", "--frozen", "--offline", "--target", triple,
		"--target-dir", filepath.Join(crateDir, "target"))
	command.Dir = crateDir
	command.Env = append(config.Env(),
		"CARGO_NET_OFFLINE=true", "CARGO_TARGET_DIR="+filepath.Join(crateDir, "target"),
		"SLIVER_SIGNATURE_FIXTURE="+fixturePath)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("Zerg Rust unit tests: %v\n%s", err, output)
	}
	verifyRustSignature()
	t.Logf("Zerg Rust unit tests passed on %s:\n%s", triple, output)
}

// prepareSignatureInterop exercises the installed Go and Rust implementations
// against each other's actual wire frames, including the context and key ID.
func prepareSignatureInterop(t *testing.T, crateDir string) (string, func()) {
	t.Helper()
	edSeed, pqSeed := bytes.Repeat([]byte{0x32}, 32), bytes.Repeat([]byte{0x73}, 32)
	private, err := signatures.NewPrivateKey(edSeed, pqSeed)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("Go and Rust hybrid envelope signature interoperability")
	frame, err := private.Sign(signatures.RoleServer, signatures.PurposeEnvelope, payload)
	if err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(crateDir, "rust-signature.bin")
	fixture := struct {
		EdSeed      string `json:"ed_seed"`
		PQSeed      string `json:"pq_seed"`
		PublicKey   string `json:"public_key"`
		ServerFrame string `json:"server_frame"`
		OutputPath  string `json:"output_path"`
	}{
		EdSeed:      base64.RawStdEncoding.EncodeToString(edSeed),
		PQSeed:      base64.RawStdEncoding.EncodeToString(pqSeed),
		PublicKey:   base64.RawStdEncoding.EncodeToString(private.PublicKey().Bytes()),
		ServerFrame: base64.RawStdEncoding.EncodeToString(frame),
		OutputPath:  outputPath,
	}
	encoded, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(crateDir, "signature-fixture.json")
	if err := os.WriteFile(fixturePath, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	return fixturePath, func() {
		rustFrame, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatalf("read Rust signature: %v", err)
		}
		verified, err := signatures.Verify(rustFrame, signatures.RoleImplant, signatures.PurposeEnvelope, private.PublicKey())
		if err != nil || !bytes.Equal(verified, payload) {
			t.Fatalf("verify Rust envelope signature: %v", err)
		}
	}
}

func requireOrSkipRust(t *testing.T, err error) {
	t.Helper()
	if os.Getenv("SLIVER_REQUIRE_RUST_TEST") == "1" {
		t.Fatal(err)
	}
	t.Skip(err)
}

func stageZergVendor(t *testing.T, crateDir string) {
	t.Helper()
	archivePath := filepath.Join("..", "..", "build", "core", "minimal", "vendor.tar.gz")
	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open pinned Zerg dependencies: %v", err)
	}
	defer func() { _ = file.Close() }()
	stream, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	reader := tar.NewReader(stream)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("read pinned Zerg dependencies: %v", err)
		}
		name := strings.TrimSuffix(header.Name, "/")
		if name != "vendor" && !strings.HasPrefix(name, "vendor/") ||
			!filepath.IsLocal(name) || path.Clean(name) != name {
			t.Fatalf("unsafe pinned Zerg dependency path %q", header.Name)
		}
		destination := filepath.Join(crateDir, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(destination, 0700); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			stageZergVendorFile(t, reader, destination, header.Size)
		default:
			t.Fatalf("unsupported pinned Zerg dependency entry %q", header.Name)
		}
	}
}

func stageZergVendorFile(t *testing.T, reader io.Reader, destination string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.CopyN(out, reader, size)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("stage pinned Zerg dependency: %v", errors.Join(copyErr, closeErr))
	}
}
