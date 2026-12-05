package zergbuild

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	buildcatalog "github.com/bishopfox/sliver/server/build/catalog"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
)

type zergTuple struct {
	target    buildplan.Target
	mode      string
	container string
}

func expectedZergTuples() []zergTuple {
	var tuples []zergTuple
	for _, target := range []struct {
		os, arch, container string
	}{
		{"darwin", "arm64", "macho"},
		{"linux", "amd64", "elf"},
		{"linux", "arm64", "elf"},
		{"windows", "amd64", "pe"},
	} {
		for _, mode := range []string{"session", "beacon"} {
			tuples = append(tuples, zergTuple{
				target: buildplan.Target{OS: target.os, Arch: target.arch},
				mode:   mode, container: target.container,
			})
		}
	}
	return tuples
}

// TestZergCatalogBuildMatrix checks every target and mode independently of
// the host's installed compiler. The live-build test uses the same matrix on
// the matching native runner.
func TestZergCatalogBuildMatrix(t *testing.T) {
	catalog, err := buildcatalog.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := catalog.Get(buildcatalog.Reference{Name: "builtin/zerg"})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Core == nil || snapshot.Core.Executor.ID != "zerg-rust-v3" ||
		snapshot.Core.Runtime.Protocol != "sliver-v1" {
		t.Fatalf("unexpected Zerg core definition: %+v", snapshot.Core)
	}
	checkZergDeclaredMatrix(t, snapshot.Core.Capabilities)
	planner := buildplan.NewPlanner(catalog, func(provider string, spec buildcatalog.Snapshot, _ buildplan.Target, toolchain buildplan.Toolchain) bool {
		return provider == "server" && spec.Reference.Name == "builtin/zerg" &&
			toolchain.Driver == "rust" && slices.Equal(toolchain.Requirements, []string{"cargo", "rustc"})
	})
	checkZergMatrixPlans(t, planner)
}

func checkZergDeclaredMatrix(t *testing.T, capabilities []buildcatalog.CoreCapability) {
	t.Helper()
	declared := make(map[zergTuple]int)
	for _, capability := range capabilities {
		if !slices.Equal(capability.Protocols, []string{"mtls"}) ||
			!slices.Equal(capability.Output.OperatorFormats, []string{"exe"}) ||
			capability.Output.Artifact.Kind != "executable" ||
			capability.Output.Artifact.GoBuildMode != "" ||
			capability.Toolchain.Driver != "rust" ||
			!slices.Equal(capability.Toolchain.Requirements, []string{"cargo", "rustc"}) {
			t.Fatalf("unexpected Zerg capability: %+v", capability)
		}
		for _, target := range capability.Targets {
			declared[zergTuple{
				target: buildplan.Target{OS: target.OS, Arch: target.Arch},
				mode:   capability.Mode, container: capability.Output.Artifact.Container,
			}]++
		}
	}
	want := make(map[zergTuple]int)
	for _, tuple := range expectedZergTuples() {
		want[tuple] = 1
	}
	if !reflect.DeepEqual(declared, want) {
		t.Fatalf("Zerg advertised target/mode matrix = %v, want %v", declared, want)
	}
}

func checkZergMatrixPlans(t *testing.T, planner *buildplan.Planner) {
	t.Helper()
	for _, tuple := range expectedZergTuples() {
		t.Run(fmt.Sprintf("%s/%s/%s", tuple.target.OS, tuple.target.Arch, tuple.mode), func(t *testing.T) {
			request := buildplan.Request{
				Name: "zerg-matrix-test", Target: tuple.target, Mode: tuple.mode,
				C2:          []buildplan.Endpoint{{Protocol: "mtls", Address: "mtls://127.0.0.1:8888"}},
				FinalFormat: "exe", Core: buildplan.Reference{Name: "builtin/zerg"},
				Provider: buildplan.ProviderPolicy{Mode: "pinned", Builder: "server"},
			}
			if tuple.mode == "beacon" {
				request.BeaconSettings = &buildplan.BeaconSettings{IntervalSeconds: 15, JitterSeconds: 3}
			}
			plan, err := planner.Plan(t.Context(), request)
			if err != nil {
				t.Fatalf("plan declared Zerg tuple: %v", err)
			}
			if len(plan.Steps) != 1 || plan.Steps[0].Spec.Name != "builtin/zerg" ||
				plan.Steps[0].Toolchain.Driver != "rust" ||
				plan.FinalArtifact.Target != tuple.target ||
				plan.FinalArtifact.Kind != "executable" ||
				plan.FinalArtifact.Container != tuple.container ||
				plan.Request.Mode != tuple.mode {
				t.Fatalf("unexpected Zerg plan: %+v", plan)
			}
		})
	}
	for _, target := range []buildplan.Target{{OS: "windows", Arch: "arm64"}, {OS: "darwin", Arch: "amd64"}} {
		request := buildplan.Request{
			Name: "zerg-unsupported-test", Target: target, Mode: "session",
			C2:          []buildplan.Endpoint{{Protocol: "mtls", Address: "mtls://127.0.0.1:8888"}},
			FinalFormat: "exe", Core: buildplan.Reference{Name: "builtin/zerg"},
			Provider: buildplan.ProviderPolicy{Mode: "pinned", Builder: "server"},
		}
		if plan, err := planner.Plan(context.Background(), request); err == nil {
			t.Errorf("unsupported target %+v planned: %+v", target, plan)
		}
	}
}
