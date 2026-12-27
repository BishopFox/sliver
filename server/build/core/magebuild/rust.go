package magebuild

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// RustConfig identifies installed tools on the builder and rustc's native target.
type RustConfig struct {
	Cargo        string `json:"cargo"`
	Rustc        string `json:"rustc"`
	CargoVersion string `json:"cargoVersion"`
	RustcVersion string `json:"rustcVersion"`
	Host         string `json:"host"`
}

// RustManifest is the v1 input for the native Rust CLI Magefile.
type RustManifest struct {
	Version     int        `json:"version"`
	RustConfig  RustConfig `json:"rustConfig"`
	SourceDir   string     `json:"sourceDir"`
	Destination string     `json:"destination"`
	ResultPath  string     `json:"resultPath"`
}

// DiscoverRust inspects the installed Cargo and rustc on the builder's PATH.
// A missing or unconfigured toolchain is an error.
func DiscoverRust(ctx context.Context) (RustConfig, error) {
	if err := ctx.Err(); err != nil {
		return RustConfig{}, err
	}
	var config RustConfig
	env := config.Env()
	cargo, err := installedRustTool(ctx, "cargo", env)
	if err != nil {
		return RustConfig{}, err
	}
	rustc, err := installedRustTool(ctx, "rustc", env)
	if err != nil {
		return RustConfig{}, err
	}
	config.Cargo, config.Rustc = cargo, rustc
	cargoInfo, err := rustToolOutput(ctx, cargo, env, "--version", "--verbose")
	if err != nil {
		return RustConfig{}, err
	}
	rustcInfo, err := rustToolOutput(ctx, rustc, env, "--version", "--verbose")
	if err != nil {
		return RustConfig{}, err
	}
	config.CargoVersion = rustVersionField(cargoInfo, "release")
	config.RustcVersion = rustVersionField(rustcInfo, "release")
	config.Host = rustVersionField(rustcInfo, "host")
	if config.CargoVersion == "" || config.RustcVersion == "" || config.Host == "" {
		return RustConfig{}, fmt.Errorf("incomplete Rust toolchain identity (cargo release %q, rustc release %q, host %q)", config.CargoVersion, config.RustcVersion, config.Host)
	}
	if cargoHost := rustVersionField(cargoInfo, "host"); cargoHost != config.Host {
		return RustConfig{}, fmt.Errorf("cargo host %q differs from rustc host %q", cargoHost, config.Host)
	}
	return config, nil
}

// Env returns the explicit child environment for an offline native build.
func (config RustConfig) Env() []string {
	env := []string{"CARGO_NET_OFFLINE=true", "RUSTUP_AUTO_INSTALL=0"}
	if config.Rustc != "" {
		env = append(env, "RUSTC="+config.Rustc)
	}
	for _, key := range []string{
		"PATH", "HOME", "USERPROFILE", "CARGO_HOME", "RUSTUP_HOME", "RUSTUP_TOOLCHAIN",
		"TMPDIR", "TEMP", "TMP", "SystemRoot", "LOCALAPPDATA", "INCLUDE", "LIB", "LIBPATH",
		"SDKROOT", "DEVELOPER_DIR",
	} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func installedRustTool(ctx context.Context, name string, env []string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("locate installed %s: %w", name, err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve installed %s path: %w", name, err)
	}
	// rustup installs its proxies as symlinks or hardlinks to its own binary.
	// Resolve the selected tool now so changing into the source directory later
	// cannot select a different toolchain via a project's rust-toolchain.toml.
	rustup := filepath.Join(filepath.Dir(path), executableName("rustup"))
	proxy, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("inspect installed %s: %w", name, err)
	}
	manager, err := os.Stat(rustup)
	if err == nil && os.SameFile(manager, proxy) {
		resolved, err := rustToolOutput(ctx, rustup, env, "which", name)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(resolved) {
			return "", fmt.Errorf("rustup returned a relative path for %s: %q", name, resolved)
		}
		return resolved, nil
	}
	return path, nil
}

func rustToolOutput(ctx context.Context, path string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if exit, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(path), strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("run %s: %w", filepath.Base(path), err)
	}
	return strings.TrimSpace(string(output)), nil
}

func rustVersionField(output, key string) string {
	for line := range strings.SplitSeq(output, "\n") {
		if value, ok := strings.CutPrefix(line, key+":"); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
