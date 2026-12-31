package gogo

/*
	Sliver Implant Framework
	Copyright (C) 2019  Bishop Fox

	This program is free software: you can redistribute it and/or modify
	it under the terms of the GNU General Public License as published by
	the Free Software Foundation, either version 3 of the License, or
	(at your option) any later version.

	This program is distributed in the hope that it will be useful,
	but WITHOUT ANY WARRANTY; without even the implied warranty of
	MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
	GNU General Public License for more details.

	You should have received a copy of the GNU General Public License
	along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bishopfox/sliver/server/assets"
	"github.com/bishopfox/sliver/server/log"
)

const (
	goDirName                      = "go"
	darwinNoCGOCheckLinknameLDFlag = "-checklinkname=0"
)

var (
	gogoLog = log.NamedLogger("gogo", "compiler")
)

// GoConfig - Env variables for Go compiler
type GoConfig struct {
	ProjectDir string

	GOOS       string
	GOARCH     string
	GOROOT     string
	GOCACHE    string
	GOMODCACHE string
	GOPROXY    string
	CGO        string
	CC         string
	CXX        string
	HTTPPROXY  string
	HTTPSPROXY string

	Obfuscation bool
	GOGARBLE    string
	GarbleSeed  string
}

// GetGoRootDir - Get the path to GOROOT
func GetGoRootDir(appDir string) string {
	return filepath.Join(appDir, goDirName)
}

// GetGoCache - Get the OS temp dir (used for GOCACHE)
func GetGoCache(appDir string) string {
	cachePath := filepath.Join(GetGoRootDir(appDir), "cache")
	os.MkdirAll(cachePath, 0700)
	return cachePath
}

// GetGoModCache - Get the GoMod cache dir
func GetGoModCache(appDir string) string {
	cachePath := filepath.Join(GetGoRootDir(appDir), "modcache")
	os.MkdirAll(cachePath, 0700)
	return cachePath
}

// Garble requires $HOME to be defined, if it's not set we use the os temp dir
func getHomeDir() string {
	home := os.Getenv("HOME")
	if home == "" {
		return os.TempDir()
	}
	return home
}

func joinPathList(paths ...string) string {
	filtered := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		filtered = append(filtered, path)
	}
	return strings.Join(filtered, string(os.PathListSeparator))
}

func goToolExecutableName(name, hostGOOS string) string {
	if hostGOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func goToolPath(goRoot string, toolName string) string {
	return filepath.Join(goRoot, "bin", goToolExecutableName(toolName, runtime.GOOS))
}

func buildCommandEnv(config GoConfig, extra map[string]string) []string {
	goBinDir := ""
	if strings.TrimSpace(config.GOROOT) != "" {
		goBinDir = filepath.Join(config.GOROOT, "bin")
	}

	env := append([]string{}, os.Environ()...)
	overrides := []string{
		fmt.Sprintf("CC=%s", config.CC),
		fmt.Sprintf("CGO_ENABLED=%s", config.CGO),
		// GOROOT explicitly selects the compiler used for implant builds. Do not
		// let a surrounding host module make that compiler switch toolchains.
		"GOTOOLCHAIN=local",
		fmt.Sprintf("GOOS=%s", config.GOOS),
		fmt.Sprintf("GOARCH=%s", config.GOARCH),
		fmt.Sprintf("GOROOT=%s", config.GOROOT),
		fmt.Sprintf("GOPATH=%s", config.ProjectDir),
		fmt.Sprintf("GOCACHE=%s", config.GOCACHE),
		fmt.Sprintf("GOMODCACHE=%s", config.GOMODCACHE),
		fmt.Sprintf("GOPROXY=%s", config.GOPROXY),
		fmt.Sprintf("HTTP_PROXY=%s", config.HTTPPROXY),
		fmt.Sprintf("HTTPS_PROXY=%s", config.HTTPSPROXY),
		fmt.Sprintf("PATH=%s", joinPathList(goBinDir, assets.GetZigDir(), os.Getenv("PATH"))),
		fmt.Sprintf("HOME=%s", getHomeDir()),
	}
	for name, value := range extra {
		overrides = append(overrides, fmt.Sprintf("%s=%s", name, value))
	}

	return append(env, overrides...)
}

// GarbleCmd - Execute a go command
func GarbleCmd(config GoConfig, cwd string, command []string) ([]byte, error) {
	return GarbleCmdContext(context.Background(), config, cwd, command)
}

// GarbleCmdContext executes a garble command and stops it when ctx is canceled.
func GarbleCmdContext(ctx context.Context, config GoConfig, cwd string, command []string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target := fmt.Sprintf("%s/%s", config.GOOS, config.GOARCH)
	if _, ok := ValidCompilerTargets(config)[target]; !ok {
		return nil, fmt.Errorf("%s", fmt.Sprintf("Invalid compiler target: %s", target))
	}
	garbleBinPath := goToolPath(config.GOROOT, "garble")
	seed := os.Getenv("SLIVER_GARBLE_SEED")
	if seed == "" {
		seed = config.GarbleSeed
	}
	if seed == "" || seed == "random" {
		seedBytes := make([]byte, 8)
		if _, err := rand.Read(seedBytes); err != nil {
			return nil, fmt.Errorf("generate garble seed: %w", err)
		}
		seed = base64.RawStdEncoding.EncodeToString(seedBytes)
	}
	garbleFlags := []string{"-seed=" + seed, "-reflect-table=encoded", "-literals", "-literals-shared", "-literals-shared-short", "-tiny"}
	command = append(garbleFlags, command...)
	cmd := exec.CommandContext(ctx, garbleBinPath, command...)
	cmd.Dir = cwd
	cmd.Env = buildCommandEnv(config, map[string]string{
		"GOGARBLE": config.GOGARBLE,
	})
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	gogoLog.Debugf("--- env ---\n")
	for _, envVar := range cmd.Env {
		gogoLog.Debugf("%s\n", envVar)
	}
	gogoLog.Infof("garble cmd: '%v'", cmd)
	err := cmd.Run()
	if err != nil {
		gogoLog.Debugf("--- env ---\n")
		for _, envVar := range cmd.Env {
			gogoLog.Debugf("%s\n", envVar)
		}
		gogoLog.Errorf("--- stdout ---\n%s\n", stdout.String())
		gogoLog.Errorf("--- stderr ---\n%s\n", stderr.String())
		gogoLog.Error(err)
	}

	return stdout.Bytes(), err
}

// GoCmd - Execute a go command
func GoCmd(config GoConfig, cwd string, command []string) ([]byte, error) {
	return GoCmdContext(context.Background(), config, cwd, command)
}

// GoCmdContext executes a Go command and stops it when ctx is canceled.
func GoCmdContext(ctx context.Context, config GoConfig, cwd string, command []string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	goBinPath := goToolPath(config.GOROOT, "go")
	cmd := exec.CommandContext(ctx, goBinPath, command...)
	cmd.Dir = cwd
	cmd.Env = buildCommandEnv(config, nil)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	gogoLog.Infof("go cmd: '%v'", cmd)
	err := cmd.Run()
	if err != nil {
		gogoLog.Infof("--- env ---\n")
		for _, envVar := range cmd.Env {
			gogoLog.Infof("%s\n", envVar)
		}
		gogoLog.Infof("--- stdout ---\n%s\n", stdout.String())
		gogoLog.Infof("--- stderr ---\n%s\n", stderr.String())
		gogoLog.Info(err)
	}

	return stdout.Bytes(), err
}

// GoBuild - Execute a go build command, returns stdout/error
func GoBuild(config GoConfig, src string, dest string, buildmode string, tags []string, ldflags []string, gcflags, asmflags string) ([]byte, error) {
	return GoBuildContext(context.Background(), config, src, dest, buildmode, tags, ldflags, gcflags, asmflags)
}

// GoBuildContext is the context-aware Go compiler entry point used by the
// build driver. It preserves GoBuild's environment, flags, Zig, and Garble
// behavior while allowing cancellation of the compiler process.
func GoBuildContext(ctx context.Context, config GoConfig, src string, dest string, buildmode string, tags []string, ldflags []string, gcflags, asmflags string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target := fmt.Sprintf("%s/%s", config.GOOS, config.GOARCH)
	if _, ok := ValidCompilerTargets(config)[target]; !ok {
		return nil, fmt.Errorf("%s", fmt.Sprintf("Invalid compiler target: %s", target))
	}
	var goCommand = []string{"build"}

	goCommand = append(goCommand, "-trimpath") // remove absolute paths from any compiled binary
	goCommand = append(goCommand, "-mod=vendor")

	if 0 < len(tags) {
		goCommand = append(goCommand, "-tags")
		goCommand = append(goCommand, tags...)
	}
	ldflags = withDarwinNoCGOLinknameCompatibility(config, ldflags)
	if 0 < len(ldflags) {
		goCommand = append(goCommand, "-ldflags")
		goCommand = append(goCommand, ldflags...)
	}
	if 0 < len(gcflags) {
		goCommand = append(goCommand, fmt.Sprintf("-gcflags=%s", gcflags))
	}
	if 0 < len(asmflags) {
		goCommand = append(goCommand, fmt.Sprintf("-asmflags=%s", asmflags))
	}
	if 0 < len(buildmode) {
		goCommand = append(goCommand, fmt.Sprintf("-buildmode=%s", buildmode))
	}
	goCommand = append(goCommand, []string{"-o", dest, "."}...)
	if config.Obfuscation {
		return GarbleCmdContext(ctx, config, src, goCommand)
	}
	return GoCmdContext(ctx, config, src, goCommand)
}

func withDarwinNoCGOLinknameCompatibility(config GoConfig, ldflags []string) []string {
	if config.GOOS != "darwin" || config.CGO != "0" || (config.GOARCH != "amd64" && config.GOARCH != "arm64") {
		return ldflags
	}

	// Reflektor's Darwin no-CGO bridge pulls the private runtime.systemstack
	// symbol, which the Go 1.27 linker rejects. Disable that linker check until
	// Reflektor stops relying on the private runtime symbol.
	joined := strings.TrimSpace(strings.Join(ldflags, " "))
	for _, flag := range strings.Fields(joined) {
		if flag == darwinNoCGOCheckLinknameLDFlag {
			return []string{joined}
		}
	}
	if joined == "" {
		return []string{darwinNoCGOCheckLinknameLDFlag}
	}
	return []string{joined + " " + darwinNoCGOCheckLinknameLDFlag}
}

// GoMod - Execute go module commands in src dir
func GoMod(config GoConfig, src string, args []string) ([]byte, error) {
	goCommand := []string{"mod"}
	goCommand = append(goCommand, args...)
	return GoCmd(config, src, goCommand)
}

// GoVersion - Execute a go version command, returns stdout/error
func GoVersion(config GoConfig) ([]byte, error) {
	var goCommand = []string{"version"}
	wd, _ := os.Getwd()
	return GoCmd(config, wd, goCommand)
}

// ValidCompilerTargets - Returns a map of valid compiler targets
func ValidCompilerTargets(config GoConfig) map[string]bool {
	validTargets := make(map[string]bool)
	for _, target := range GoToolDistList(config) {
		validTargets[target] = true
	}
	return validTargets
}

// GoToolDistList - Get a list of supported GOOS/GOARCH pairs
func GoToolDistList(config GoConfig) []string {
	var goCommand = []string{"tool", "dist", "list"}
	wd, _ := os.Getwd()
	data, err := GoCmd(config, wd, goCommand)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	return lines
}
