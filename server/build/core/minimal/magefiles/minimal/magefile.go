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
	"runtime"
	"slices"
	"strings"
)

type rustConfig struct {
	Cargo        string `json:"cargo"`
	Rustc        string `json:"rustc"`
	CargoVersion string `json:"cargoVersion"`
	RustcVersion string `json:"rustcVersion"`
	Host         string `json:"host"`
}

type buildManifest struct {
	Version      int        `json:"version"`
	RustConfig   rustConfig `json:"rustConfig"`
	SourceDir    string     `json:"sourceDir"`
	BinDir       string     `json:"binDir"`
	MaterialPath string     `json:"materialPath"`
	OutputName   string     `json:"outputName"`
}

// Build accepts the private manifest from the programmatic runner or Mage CLI.
func Build(ctx context.Context, manifestPath string) error {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest buildManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	config := manifest.RustConfig
	if manifest.Version != 1 || !filepath.IsAbs(config.Cargo) || !filepath.IsAbs(config.Rustc) ||
		config.CargoVersion == "" || config.RustcVersion == "" || config.Host == "" ||
		!filepath.IsAbs(manifest.SourceDir) || !filepath.IsAbs(manifest.BinDir) ||
		!filepath.IsAbs(manifest.MaterialPath) || manifest.OutputName == "" ||
		filepath.Base(manifest.OutputName) != manifest.OutputName ||
		manifest.OutputName == "." || manifest.OutputName == ".." {
		return errors.New("incomplete minimal Rust core manifest")
	}
	for _, tool := range []struct{ path, version string }{
		{config.Cargo, config.CargoVersion}, {config.Rustc, config.RustcVersion},
	} {
		if err := checkCompiler(ctx, tool.path, tool.version, config.Host); err != nil {
			return err
		}
	}
	material, err := os.ReadFile(manifest.MaterialPath)
	if err != nil {
		return err
	}
	if !json.Valid(material) {
		return errors.New("invalid minimal core material")
	}
	if err := os.WriteFile(filepath.Join(manifest.SourceDir, "config.json"), material, 0600); err != nil {
		return err
	}
	targetDir := filepath.Join(manifest.SourceDir, "target")
	if runtime.GOOS == "windows" {
		// Keep MSVC linker inputs below the legacy Windows path limit.
		targetDir = filepath.Join(filepath.Dir(manifest.SourceDir), "t")
	}
	cmd := exec.CommandContext(ctx, config.Cargo,
		"--config", filepath.Join(manifest.SourceDir, ".cargo", "config.toml"),
		"build", "--frozen", "--release", "--bin", "zerg",
		"--target", config.Host, "--target-dir", targetDir,
		"--message-format=json-render-diagnostics")
	cmd.Dir = manifest.SourceDir
	cmd.Env = append(os.Environ(), "RUSTC="+config.Rustc)
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		printCargoDiagnostics(output)
		return fmt.Errorf("compile minimal Rust core: %w", err)
	}
	executable, err := cargoExecutable(output, targetDir)
	if err != nil {
		return err
	}
	if err := os.Rename(executable, filepath.Join(manifest.BinDir, manifest.OutputName)); err != nil {
		return fmt.Errorf("publish minimal Rust core: %w", err)
	}
	result, err := json.Marshal(struct {
		Primary     string `json:"primary"`
		DisplayName string `json:"displayName"`
	}{Primary: manifest.OutputName, DisplayName: manifest.OutputName})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(manifest.BinDir, "result.json"), result, 0600)
}

func checkCompiler(ctx context.Context, path, version, host string) error {
	output, err := exec.CommandContext(ctx, path, "--version", "--verbose").Output()
	if err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	var release, reportedHost string
	for line := range strings.Lines(string(output)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		switch key {
		case "release":
			release = value
		case "host":
			reportedHost = value
		}
	}
	if release != version || reportedHost != host {
		return fmt.Errorf("%s reports %s on %s, expected %s on %s", path, release, reportedHost, version, host)
	}
	return nil
}

func cargoExecutable(output []byte, targetDir string) (string, error) {
	for line := range bytes.Lines(output) {
		var message struct {
			Reason     string `json:"reason"`
			Executable string `json:"executable"`
			Target     struct {
				Name string   `json:"name"`
				Kind []string `json:"kind"`
			} `json:"target"`
		}
		if err := json.Unmarshal(line, &message); err != nil {
			return "", fmt.Errorf("decode Cargo build message: %w", err)
		}
		if message.Reason == "compiler-artifact" && message.Target.Name == "zerg" &&
			slices.Contains(message.Target.Kind, "bin") && filepath.IsAbs(message.Executable) {
			relative, err := filepath.Rel(targetDir, message.Executable)
			if err != nil || !filepath.IsLocal(relative) {
				return "", errors.New("Cargo reported an executable outside the private target directory")
			}
			info, err := os.Lstat(message.Executable)
			if err != nil || !info.Mode().IsRegular() {
				return "", errors.New("Cargo reported a missing or non-regular executable")
			}
			return message.Executable, nil
		}
	}
	return "", errors.New("Cargo did not report the minimal core executable")
}

func printCargoDiagnostics(output []byte) {
	for line := range bytes.Lines(output) {
		var message struct {
			Reason  string `json:"reason"`
			Message struct {
				Rendered string `json:"rendered"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &message) == nil && message.Reason == "compiler-message" {
			_, _ = os.Stderr.WriteString(message.Message.Rendered)
		}
	}
}
