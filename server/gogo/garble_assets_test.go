//go:build !sliver_lint

package gogo

import (
	"runtime"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/server/assets"
)

func TestGarbleCmdAcceptsBundledFlags(t *testing.T) {
	config := GoConfig{
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
		GOROOT: GetGoRootDir(assets.GetRootAppDir()),
	}

	// The test harness unpacks the bundled tools before running unit tests.
	// Check the real argument parser without compiling an implant so toolchain
	// updates that remove flags also fail in --skip-generate runs.
	output, err := GarbleCmd(config, t.TempDir(), []string{"version"})
	if err != nil {
		t.Fatalf("bundled Garble rejected the default flags: %v", err)
	}
	if !strings.Contains(string(output), "mvdan.cc/garble") {
		t.Fatalf("unexpected garble version output: %q", string(output))
	}
}
