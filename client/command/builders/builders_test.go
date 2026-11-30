package builders

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/client/console"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
)

func TestBuilderStatusColumns(t *testing.T) {
	now := time.Unix(1_700_000_120, 0)
	cpu, memory, age, availability := builderStatusColumns(&clientpb.BuilderStatus{
		EffectiveCPUCores:    8,
		AvailableMemoryBytes: 1_499_999,
		ReportedUnix:         now.Add(-90 * time.Second).Unix(),
		Online:               true,
		Available:            true,
	}, now)
	if cpu != "8" || memory != "1" || age != "1m30s" || availability != "available" {
		t.Fatalf("unexpected status columns: %q %q %q %q", cpu, memory, age, availability)
	}

	_, memory, _, availability = builderStatusColumns(&clientpb.BuilderStatus{
		AvailableMemoryBytes: 1_500_000,
		ReportedUnix:         now.Unix(),
		Online:               true,
	}, now)
	if memory != "2" || availability != "unavailable" {
		t.Fatalf("rounded MB or availability mismatch: %q %q", memory, availability)
	}

	_, _, age, availability = builderStatusColumns(nil, now)
	if age != "never" || availability != "unavailable" {
		t.Fatalf("missing report columns: %q %q", age, availability)
	}
}

func TestBuilderSpecSupportIncludesExactDigests(t *testing.T) {
	first := &clientpb.BuildSpecRef{Name: "builtin/sliver", Version: "1", Digest: "sha256:aaaaaaaa"}
	second := &clientpb.BuildSpecRef{Name: "builtin/donut", Version: "1", Digest: "sha256:bbbbbbbb"}
	got := builderSpecSupport([]*clientpb.BuildSpecRef{first, second})
	if !strings.Contains(got, first.Digest) || !strings.Contains(got, second.Digest) ||
		strings.Index(got, second.Name) > strings.Index(got, first.Name) {
		t.Fatalf("unexpected spec support: %q", got)
	}
}

func TestBuilderToolchainInventory(t *testing.T) {
	now := time.Unix(1_700_000_120, 0)
	target := &clientpb.BuildTarget{GOOS: "linux", GOARCH: "amd64"}
	rust := &clientpb.BuilderToolchainStatus{
		Driver: "rust", Target: target, Identity: "rustc fixture",
		Requirements: []string{"rustc", "cargo"}, Available: true,
	}
	builders := []*clientpb.Builder{
		{Name: "two", Status: &clientpb.BuilderStatus{
			ReportedUnix: now.Add(-90 * time.Second).Unix(),
			Toolchains: []*clientpb.BuilderToolchainStatus{rust, nil, {
				Driver: "go", Target: target,
			}, rust},
		}},
		nil,
		{Name: "legacy", Targets: []*clientpb.CompilerTarget{{GOOS: "linux", GOARCH: "amd64"}}},
		{Name: "empty", Status: &clientpb.BuilderStatus{
			Online: true, ReportedUnix: now.Unix(), Toolchains: []*clientpb.BuilderToolchainStatus{nil},
		}},
	}
	got := strings.Split(strings.TrimSpace(builderToolchainTable(builders, now).RenderCSV()), "\n")
	want := []string{
		"Builder,Builder Status,Report Age,Driver,Target,Requirements,Identity,Reported Availability",
		"empty,unavailable,0s,-,-,-,-,unreported",
		"legacy,unavailable,never,-,-,-,-,unreported",
		"two,offline,1m30s,go,linux/amd64,-,unreported,unavailable",
		`two,offline,1m30s,rust,linux/amd64,"cargo, rustc",rustc fixture,available`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected toolchain inventory:\n%s", strings.Join(got, "\n"))
	}
	if rust.Requirements[0] != "rustc" {
		t.Fatal("rendering modified the reported requirements")
	}
}

type builderInventoryRPC struct {
	rpcpb.SliverRPCClient
	calls int
}

func (rpc *builderInventoryRPC) Builders(context.Context, *commonpb.Empty, ...grpc.CallOption) (*clientpb.Builders, error) {
	rpc.calls++
	return &clientpb.Builders{Builders: []*clientpb.Builder{{
		Name: "fixture-builder",
		Status: &clientpb.BuilderStatus{Toolchains: []*clientpb.BuilderToolchainStatus{{
			Driver: "rust", Identity: "fixture-toolchain-identity",
		}}},
	}}}, nil
}

func TestBuildersToolchainViewIsOptIn(t *testing.T) {
	t.Setenv("SLIVER_CLIENT_ROOT_DIR", t.TempDir())
	rpc := &builderInventoryRPC{}
	con := console.NewConsole(false)
	if err := console.StartClient(con, rpc, nil, nil, nil, nil, false, ""); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name         string
		args         []string
		showIdentity bool
	}{
		{name: "default", args: []string{}},
		{name: "toolchains", args: []string{"--toolchains"}, showIdentity: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := rpc.calls
			output := runBuildersCommand(t, con, test.args)
			if rpc.calls != before+1 {
				t.Fatalf("Builders RPC calls = %d, want 1", rpc.calls-before)
			}
			if !strings.Contains(output, "fixture-builder") {
				t.Fatalf("expected the returned builder in the table, got %q", output)
			}
			if got := strings.Contains(output, "fixture-toolchain-identity"); got != test.showIdentity {
				t.Fatalf("toolchain identity shown = %t, want %t, output %q", got, test.showIdentity, output)
			}
			if got := strings.Contains(output, "Compiler Targets"); got == test.showIdentity {
				t.Fatalf("unexpected default inventory column visibility %t, output %q", got, output)
			}
		})
	}
}

func runBuildersCommand(t *testing.T, con *console.SliverClient, args []string) string {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "builders-output-*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := output.Close(); err != nil {
			t.Error(err)
		}
	}()
	previous := os.Stdout
	os.Stdout = output
	defer func() { os.Stdout = previous }()

	cmd := Commands(con)[0]
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := output.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
