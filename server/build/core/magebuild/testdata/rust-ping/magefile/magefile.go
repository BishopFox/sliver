//go:build mage

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Build compiles the dependency-free, local rust-ping command for this host.
func Build(ctx context.Context, manifestPath string) error {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest struct {
		Version                            int
		RustConfig                         struct{ Cargo, Rustc, CargoVersion, RustcVersion, Host string }
		SourceDir, Destination, ResultPath string
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	cfg := manifest.RustConfig
	if manifest.Version != 1 || cfg.Host == "" || !filepath.IsAbs(cfg.Cargo) || !filepath.IsAbs(cfg.Rustc) {
		return errors.New("rust-ping requires native Cargo and rustc in the v1 Rust manifest")
	}
	if err := checkCompiler(ctx, cfg.Cargo, cfg.CargoVersion, cfg.Host); err != nil {
		return err
	}
	if err := checkCompiler(ctx, cfg.Rustc, cfg.RustcVersion, cfg.Host); err != nil {
		return err
	}
	targetDir := filepath.Join(manifest.SourceDir, "target")
	cmd := exec.CommandContext(ctx, cfg.Cargo, "build", "--frozen", "--bin", "rust-ping",
		"--target", cfg.Host, "--target-dir", targetDir, "--message-format=json-render-diagnostics")
	cmd.Dir = manifest.SourceDir
	cmd.Env = append(os.Environ(), "RUSTC="+cfg.Rustc)
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return err
	}
	executable, err := pingExecutable(output)
	if err != nil {
		return err
	}
	if err := os.Rename(executable, manifest.Destination); err != nil {
		return err
	}
	name := filepath.Base(manifest.Destination)
	result, err := json.Marshal(map[string]string{"primary": name, "displayName": name})
	if err != nil {
		return err
	}
	return os.WriteFile(manifest.ResultPath, result, 0600)
}

func pingExecutable(output []byte) (string, error) {
	for line := range bytes.Lines(output) {
		var message struct {
			Reason     string
			Executable string
			Target     struct {
				Name string
				Kind []string
			}
		}
		if err := json.Unmarshal(line, &message); err != nil {
			return "", fmt.Errorf("decode Cargo build message: %w", err)
		}
		if message.Reason == "compiler-artifact" && message.Target.Name == "rust-ping" &&
			slices.Contains(message.Target.Kind, "bin") && filepath.IsAbs(message.Executable) {
			return message.Executable, nil
		}
	}
	return "", errors.New("Cargo did not report the rust-ping executable")
}

func checkCompiler(ctx context.Context, path, version, host string) error {
	output, err := exec.CommandContext(ctx, path, "--version", "--verbose").Output()
	if err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	var release, triple string
	for line := range strings.Lines(string(output)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		switch key {
		case "release":
			release = value
		case "host":
			triple = value
		}
	}
	if release == "" || release != version || triple != host {
		return fmt.Errorf("%s reports %s on %s, expected %s on %s", path, release, triple, version, host)
	}
	return nil
}
