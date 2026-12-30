//go:build sliver_generate

package generate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/assets"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/gogo"
	"github.com/bishopfox/sliver/util/protogen"
)

type staticProtobufBuildCase struct {
	goos, goarch string
	dns, debug   bool
}

// Retained workspaces must build without extra protobuf tags or upstream
// protobuf runtime dependencies, including after production import relocation.
func TestStaticProtobufWorkspaceCompile(t *testing.T) {
	for _, tc := range staticProtobufBuildCases() {
		t.Run(fmt.Sprintf("%s_%s/DNS=%t/debug=%t", tc.goos, tc.goarch, tc.dns, tc.debug), func(t *testing.T) {
			testStaticProtobufWorkspaceCase(t, tc)
		})
	}
	t.Run("prepared-worker", testStaticPreparedWorker)
}

func staticProtobufBuildCases() []staticProtobufBuildCase {
	var cases []staticProtobufBuildCase
	seen := make(map[[2]string]bool)
	for _, target := range [][2]string{{runtime.GOOS, runtime.GOARCH}, {"linux", "amd64"}, {"windows", "amd64"}} {
		if seen[target] {
			continue
		}
		seen[target] = true
		for _, dns := range []bool{false, true} {
			cases = append(cases, staticProtobufBuildCase{target[0], target[1], dns, true})
		}
	}
	return append(cases, staticProtobufBuildCase{runtime.GOOS, runtime.GOARCH, true, false})
}

func testStaticProtobufWorkspaceCase(t *testing.T, tc staticProtobufBuildCase) {
	t.Helper()
	name := fmt.Sprintf("staticpb_%s_%s_%t_%t", tc.goos, tc.goarch, tc.dns, tc.debug)
	config := &clientpb.ImplantConfig{
		GOOS: tc.goos, GOARCH: tc.goarch, Debug: tc.debug,
		Format: clientpb.OutputFormat_EXECUTABLE, NetGoEnabled: true,
		IncludeMTLS: true, IncludeDNS: tc.dns,
		C2: []*clientpb.ImplantC2{{URL: "mtls://127.0.0.1:8888"}},
	}
	if tc.dns {
		config.C2 = append(config.C2, &clientpb.ImplantC2{URL: "dns://staticpb.example.com"})
	}
	build, err := GenerateConfig(name, config)
	if err != nil {
		t.Fatal(err)
	}
	appDir := assets.GetRootAppDir()
	goConfig := &gogo.GoConfig{
		GOOS: tc.goos, GOARCH: tc.goarch, CGO: "0", GOPROXY: "off",
		GOROOT: staticWorkspaceGoRoot(t), GOCACHE: gogo.GetGoCache(appDir),
		GOMODCACHE: gogo.GetGoModCache(appDir),
	}
	sourceDir, err := renderSliverGoCode(t.Context(), name, build, config, goConfig, configs.GenerateDefaultHTTPC2Config().ImplantConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupGeneratedArtifacts(t, filepath.Join(goConfig.ProjectDir, "bin", "compile-test"))
	})
	if tc.debug {
		assertStaticWorkspaceCodecSelection(t, sourceDir)
	}
	deps := runStaticWorkspaceGo(t, goConfig, sourceDir, "list", "-deps", "-mod=vendor", "-tags=netgo", ".")
	assertStaticWorkspaceDependencies(t, tc, deps)
	compileStaticWorkspace(t, goConfig, sourceDir)
	if tc.debug && tc.goos == runtime.GOOS && tc.goarch == runtime.GOARCH {
		replayStaticWorkspaceTests(t, goConfig, sourceDir, tc.dns)
	}
}

func assertStaticWorkspaceCodecSelection(t *testing.T, sourceDir string) {
	t.Helper()
	for _, upstream := range []string{implantUpstreamCodec, dnsUpstreamCodec} {
		if _, err := os.Stat(filepath.Join(sourceDir, "implant", "sliver", filepath.FromSlash(upstream))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("upstream codec retained in workspace: %s: %v", upstream, err)
		}
	}
}

func assertStaticWorkspaceDependencies(t *testing.T, tc staticProtobufBuildCase, deps string) {
	t.Helper()
	hasStaticRuntime, hasDNS := false, false
	for _, dependency := range strings.Fields(deps) {
		if dependency == "google.golang.org/protobuf" || strings.HasPrefix(dependency, "google.golang.org/protobuf/") {
			t.Fatalf("implant imports upstream protobuf dependency %s", dependency)
		}
		hasStaticRuntime = hasStaticRuntime || dependency == "github.com/sliverarmory/protoc-wasm/staticproto"
		hasDNS = hasDNS || strings.HasSuffix(dependency, "/protobuf/dnspb")
		if !tc.debug && strings.HasPrefix(dependency, "github.com/bishopfox/sliver/") {
			t.Fatalf("production workspace retains original module dependency %s", dependency)
		}
	}
	if !hasStaticRuntime || hasDNS != tc.dns {
		t.Fatalf("unexpected protobuf closure: static=%t DNS=%t (want DNS=%t)", hasStaticRuntime, hasDNS, tc.dns)
	}
}

func compileStaticWorkspace(t *testing.T, config *gogo.GoConfig, sourceDir string) {
	t.Helper()
	output := filepath.Join(t.TempDir(), "compile-test")
	if config.GOOS == "windows" {
		output += ".exe"
	}
	buildArgs := []string{"build", "-mod=vendor", "-tags=netgo", "-o", output}
	// Match GoBuildContext's existing Darwin no-CGO compatibility flag.
	if config.GOOS == "darwin" {
		buildArgs = append(buildArgs, "-ldflags=-checklinkname=0")
	}
	runStaticWorkspaceGo(t, config, sourceDir, append(buildArgs, ".")...)
	if info, err := os.Stat(output); err != nil || info.Size() == 0 {
		t.Fatalf("missing compiled output: %v", err)
	}
}

func replayStaticWorkspaceTests(t *testing.T, config *gogo.GoConfig, sourceDir string, dns bool) {
	t.Helper()
	// The outer integration test is run through go-tests.sh. Only shared tests
	// are executed here; the generated implant programs are never launched.
	testArgs := []string{"test", "-mod=vendor", "-tags=netgo", "-count=1"}
	if config.GOOS == "darwin" {
		testArgs = append(testArgs, "-ldflags=-checklinkname=0")
	}
	runStaticWorkspaceGo(t, config, sourceDir, append(testArgs, "./implant/sliver/source/protobufcodec")...)
	if dns {
		dnsArgs := append(append([]string{}, testArgs...), "-run", "^Test(SplitBuffer|PollAndClearMsgRoundTrip|SubdataSpace|JoinSubdata)", "./implant/sliver/source/transports/dnsclient")
		runStaticWorkspaceGo(t, config, sourceDir, dnsArgs...)
	}
}

func testStaticPreparedWorker(t *testing.T) {
	name := "staticpb_prepared_worker"
	config := &clientpb.ImplantConfig{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Debug: true,
		Format: clientpb.OutputFormat_EXECUTABLE, NetGoEnabled: true,
		IncludeMTLS: true, IncludeDNS: true,
		C2: []*clientpb.ImplantC2{{URL: "mtls://127.0.0.1:8888"}, {URL: "dns://staticpb.example.com"}},
	}
	build, err := GenerateConfig(name, config)
	if err != nil {
		t.Fatal(err)
	}
	build.ID = "staticpb-prepared-build"
	artifact, err := sliverOutputArtifact(config)
	if err != nil {
		t.Fatal(err)
	}
	plan := buildplan.Plan{
		Request: buildplan.Request{Name: name, Target: artifact.Target},
		Steps: []buildplan.Step{{
			Kind: "core", Spec: buildplan.Reference{Name: "builtin/sliver"}, Output: artifact,
		}},
	}
	prepared := &clientpb.ExternalImplantConfig{
		Build: build, Config: config, HTTPC2: configs.GenerateDefaultHTTPC2Config(),
	}
	result, err := CompilePreparedSliverCore(t.Context(), plan, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if result.BuildID != build.ID || result.ImplantName != name || len(result.Data) == 0 {
		t.Fatal("prepared worker did not return the assigned build artifact")
	}
	if !strings.Contains(result.ToolchainIdentity, protogen.Identity()) {
		t.Fatalf("prepared worker omitted protobuf toolchain identity: %s", result.ToolchainIdentity)
	}
	entries, err := os.ReadDir(generatedProjectDir(config.GOOS, config.GOARCH, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatal("prepared worker retained its private build workspace")
	}
}

func staticWorkspaceGoRoot(t *testing.T) string {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), goTool, "env", "GOROOT")
	command.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	output, err := command.Output()
	if err != nil {
		t.Fatalf("query Go toolchain root: %v", err)
	}
	root := strings.TrimSpace(string(output))
	if root == "" {
		t.Fatal("go env GOROOT returned an empty path")
	}
	return root
}

func runStaticWorkspaceGo(t *testing.T, config *gogo.GoConfig, sourceDir string, args ...string) string {
	t.Helper()
	tool := "go"
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	command := exec.CommandContext(t.Context(), filepath.Join(config.GOROOT, "bin", tool), args...)
	command.Dir = sourceDir
	command.Env = append(os.Environ(),
		"GOOS="+config.GOOS, "GOARCH="+config.GOARCH, "GOROOT="+config.GOROOT,
		"GOCACHE="+config.GOCACHE, "GOMODCACHE="+config.GOMODCACHE,
		"GOPROXY=off", "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "CGO_ENABLED=0",
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("workspace go %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return string(output)
}
