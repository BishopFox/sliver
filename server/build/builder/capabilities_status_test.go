package builder

import (
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

func TestRustToolchainStatusDoesNotUseBuiltinIdentity(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	declared := []*clientpb.BuilderToolchainStatus{{
		Driver:       "rust",
		Target:       &clientpb.BuildTarget{GOOS: "linux", GOARCH: "amd64"},
		Requirements: []string{"cargo", "rustc"},
		Available:    true,
	}}
	status := currentToolchainStatuses(declared)
	if len(status) != 1 || status[0].Available || status[0].Identity != "" {
		t.Fatalf("missing Rust compiler was reported available: %+v", status)
	}
}
