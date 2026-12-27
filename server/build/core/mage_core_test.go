package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bishopfox/sliver/server/build/core/magebuild"
	"github.com/bishopfox/sliver/server/build/core/workspace"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
)

const fixtureMagefile = `//go:build mage

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

func Build(ctx context.Context, manifestPath string) error {
	if err := ctx.Err(); err != nil { return err }
	data, err := os.ReadFile(manifestPath)
	if err != nil { return err }
	var input struct { SourceDir, BinDir, MaterialPath string }
	if err := json.Unmarshal(data, &input); err != nil { return err }
	material, err := os.ReadFile(input.MaterialPath)
	if err != nil { return err }
	if string(material) != "crypto-material" { return errors.New("wrong material") }
	source, err := os.ReadFile(filepath.Join(input.SourceDir, "payload.txt"))
	if err != nil { return err }
	if err := os.WriteFile(filepath.Join(input.BinDir, "payload.bin"), source, 0600); err != nil { return err }
	return os.WriteFile(filepath.Join(input.BinDir, "result.json"), []byte("{\"primary\":\"payload.bin\",\"displayName\":\"payload.bin\"}"), 0600)
}
`

func TestMageCoreAdapterPreservesLiteralSourceAndMaterial(t *testing.T) {
	goCmd, err := exec.LookPath("go")
	if err != nil {
		t.Skip("host Go compiler unavailable")
	}
	root := t.TempDir()
	installedMage := filepath.Join(root, "installed", "magefiles")
	if err := os.MkdirAll(installedMage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installedMage, "magefile.go"), []byte(fixtureMagefile), 0600); err != nil {
		t.Fatal(err)
	}
	digest, err := magebuild.DigestBundle(installedMage)
	if err != nil {
		t.Fatal(err)
	}
	artifact := buildplan.Artifact{Kind: "shellcode", Container: "raw", Target: buildplan.Target{OS: "linux", Arch: "amd64"}}
	plan := buildplan.Plan{
		Request:       buildplan.Request{Name: "example", Target: artifact.Target},
		Steps:         []buildplan.Step{{ID: "core", Kind: "core", Provider: "server", Output: artifact, Toolchain: buildplan.Toolchain{Driver: "fixture"}}},
		FinalArtifact: artifact,
	}
	var stderr bytes.Buffer
	adapter := MageCoreAdapter{
		ID: "fixture-mage-v1", AppDir: root,
		BindingSpec:  MageBinding{SourceMode: "copy", Magefile: "magefiles", Target: "Build"},
		Source:       fstest.MapFS{"payload.txt": &fstest.MapFile{Data: []byte("literal {{ .Value }}")}},
		Magefiles:    fstest.MapFS{"magefiles/magefile.go": &fstest.MapFile{Data: []byte(fixtureMagefile)}},
		BundleDigest: digest, GoCmd: goCmd, Stderr: &stderr,
		Available: func(target buildplan.Target, toolchain buildplan.Toolchain) bool {
			return target == artifact.Target && toolchain.Driver == "fixture"
		},
		Prepare: func(context.Context, buildplan.Plan) ([]byte, error) {
			return []byte("crypto-material"), nil
		},
		Manifest: func(_ context.Context, _ buildplan.Plan, work *workspace.Workspace, materialPath string) ([]byte, error) {
			return json.Marshal(struct {
				SourceDir, BinDir, MaterialPath string
			}{work.SourceDir, work.BinDir, materialPath})
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := adapter.Build(ctx, plan)
	if err != nil {
		t.Fatalf("Mage fixture build: %v\n%s", err, stderr.String())
	}
	if !bytes.Equal(result.Data, []byte("literal {{ .Value }}")) || result.FileName != "payload.bin" || result.BuildID == "" {
		t.Fatalf("literal source or artifact was changed: %+v", result)
	}
	builds, err := filepath.Glob(filepath.Join(root, "slivers", "linux", "amd64", "example", "*"))
	if err != nil || len(builds) != 0 {
		t.Fatalf("private source/material workspace remained after acceptance: %v, %v", builds, err)
	}
	adapter.KeepWorkspace = true
	checkMageCoreRetention(ctx, t, &adapter, plan, &stderr)
	checkMageCoreBinding(t, adapter, artifact.Target)
}

func checkMageCoreRetention(ctx context.Context, t *testing.T, adapter *MageCoreAdapter, plan buildplan.Plan, stderr *bytes.Buffer) {
	t.Helper()
	root := adapter.AppDir
	retained, err := adapter.Build(ctx, plan)
	if err != nil {
		t.Fatalf("retained Mage fixture build: %v\n%s", err, stderr.String())
	}
	retainedPath := retained.WorkspacePath
	defer func() {
		if retainedPath != "" {
			_ = workspace.RemoveOutputWorkspace(root, "linux", "amd64", "example",
				filepath.Join(retainedPath, "bin", retained.FileName))
		}
	}()
	if retainedPath == "" || !filepath.IsAbs(retainedPath) {
		t.Fatalf("retained Mage workspace path = %q", retainedPath)
	}
	for _, relative := range []string{"src/payload.txt", "inputs/material.bin", "bin/payload.bin"} {
		info, err := os.Stat(filepath.Join(retainedPath, relative))
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("retained workspace path %s is not a regular file: %v, %v", relative, info, err)
		}
		// Windows reports file attributes rather than POSIX permission bits.
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("retained workspace file %s has mode %o, want 600", relative, info.Mode().Perm())
		}
	}
	if err := workspace.RemoveOutputWorkspace(root, "linux", "amd64", "example",
		filepath.Join(retainedPath, "bin", retained.FileName)); err != nil {
		t.Fatal(err)
	}
	retainedPath = ""
	adapter.Manifest = func(context.Context, buildplan.Plan, *workspace.Workspace, string) ([]byte, error) {
		return nil, errors.New("injected manifest failure")
	}
	if _, err := adapter.Build(ctx, plan); err == nil || !strings.Contains(err.Error(), "injected manifest failure") {
		t.Fatalf("retained Mage fixture accepted a broken manifest: %v", err)
	}
	builds, err := filepath.Glob(filepath.Join(root, "slivers", "linux", "amd64", "example", "*"))
	if err != nil || len(builds) != 0 {
		t.Fatalf("failed retained build left a private workspace: %v, %v", builds, err)
	}
}

func checkMageCoreBinding(t *testing.T, adapter MageCoreAdapter, target buildplan.Target) {
	t.Helper()
	if got := adapter.Binding(); got.Magefile != "magefiles" || got.SourceMode != "copy" {
		t.Fatalf("wrong installed Mage binding: %+v", got)
	}
	if !adapter.Supports(target, buildplan.Toolchain{Driver: "fixture"}) ||
		adapter.Supports(target, buildplan.Toolchain{Driver: "other"}) {
		t.Fatal("Mage core advertised an unavailable toolchain")
	}
}

func TestMageCoreAdapterRejectsUnboundOrTransformedBuild(t *testing.T) {
	adapter := MageCoreAdapter{ID: "fixture", AppDir: t.TempDir(), BindingSpec: MageBinding{
		SourceMode: "none", Magefile: "../outside", Target: "Build",
	}, Magefiles: fstest.MapFS{"magefiles/magefile.go": &fstest.MapFile{Data: []byte(fixtureMagefile)}},
		BundleDigest: "sha256:" + strings.Repeat("0", 64),
		Manifest: func(context.Context, buildplan.Plan, *workspace.Workspace, string) ([]byte, error) {
			return []byte(`{}`), nil
		},
	}
	if err := adapter.validate(); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("unsafe Magefile path was accepted: %v", err)
	}
	adapter.BindingSpec.Magefile = "magefiles"
	adapter.Available = func(buildplan.Target, buildplan.Toolchain) bool { return true }
	if err := adapter.validate(); err != nil {
		t.Fatalf("safe Magefile path was rejected: %v", err)
	}
	artifact := buildplan.Artifact{Kind: "shellcode", Container: "raw", Target: buildplan.Target{OS: "linux", Arch: "amd64"}}
	plan := buildplan.Plan{
		Request:       buildplan.Request{Target: artifact.Target},
		Steps:         []buildplan.Step{{Kind: "core", Provider: "server", Output: artifact}, {Kind: "transform"}},
		FinalArtifact: artifact,
	}
	if _, err := adapter.Build(context.Background(), plan); err == nil || !strings.Contains(err.Error(), "one direct") {
		t.Fatalf("unimplemented transform path was accepted: %v", err)
	}
}
