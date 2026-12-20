//go:build sliver_generate

package generate

import (
	"runtime"
	"testing"
)

// TestHybridSignatureTransportBuilds checks the rendered, non-debug implant
// source as well as a 32-bit DNS build. Direct source transport tests cannot
// catch missing templates, embedded packages, or target-specific crypto APIs.
func TestHybridSignatureTransportBuilds(t *testing.T) {
	if !SupportedCompilerTargets[runtime.GOOS+"/"+runtime.GOARCH] {
		t.Skip("host is not a supported implant target")
	}
	t.Run("native_session", func(t *testing.T) { multiExe(t, runtime.GOOS, runtime.GOARCH, false, false) })
	t.Run("native_beacon", func(t *testing.T) { multiExe(t, runtime.GOOS, runtime.GOARCH, true, false) })
	t.Run("native_pivot", func(t *testing.T) { tcpPivotExe(t, runtime.GOOS, runtime.GOARCH, false) })
	t.Run("dns_linux_386", func(t *testing.T) { dnsExe(t, "linux", "386", false, false) })
}
