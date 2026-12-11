package magebuild

import (
	"errors"
	"os/exec"
	"slices"
	"testing"
)

func TestDiscoverRustUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := DiscoverRust(t.Context()); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("expected missing compiler tool, got %v", err)
	}
}

func TestRustConfigEnv(t *testing.T) {
	rustupHome := t.TempDir()
	t.Setenv("RUSTUP_HOME", rustupHome)
	t.Setenv("CC", "selected-c-compiler")
	t.Setenv("HOST_CXX", "selected-cxx-compiler")
	t.Setenv("CARGO_REGISTRIES_PRIVATE_TOKEN", "test-token")
	t.Setenv("RUSTUP_AUTO_INSTALL", "1")
	config := RustConfig{Rustc: "selected-rustc"}
	env := config.Env()
	for _, want := range []string{
		"RUSTC=selected-rustc", "CARGO_NET_OFFLINE=true", "RUSTUP_AUTO_INSTALL=0", "RUSTUP_HOME=" + rustupHome,
	} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %q", want)
		}
	}
	if slices.Contains(env, "CARGO_REGISTRIES_PRIVATE_TOKEN=test-token") || slices.Contains(env, "RUSTUP_AUTO_INSTALL=1") ||
		slices.Contains(env, "CC=selected-c-compiler") || slices.Contains(env, "HOST_CXX=selected-cxx-compiler") {
		t.Error("unexpected builder environment propagated")
	}
}
