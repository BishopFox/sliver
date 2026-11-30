package profile

import (
	"reflect"
	"testing"

	buildcatalog "github.com/bishopfox/sliver/server/build/catalog"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
)

func TestDefaultZergProfileFollowsCatalogAndTarget(t *testing.T) {
	catalog, err := buildcatalog.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	core, err := catalog.Get(buildcatalog.Reference{Name: "builtin/zerg", Version: "2.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		native    buildplan.Target
		want      buildplan.Target
		container string
	}{
		{"native Darwin", buildplan.Target{OS: "darwin", Arch: "arm64"}, buildplan.Target{OS: "darwin", Arch: "arm64"}, "macho"},
		{"native Linux", buildplan.Target{OS: "linux", Arch: "arm64"}, buildplan.Target{OS: "linux", Arch: "arm64"}, "elf"},
		{"native Windows", buildplan.Target{OS: "windows", Arch: "amd64"}, buildplan.Target{OS: "windows", Arch: "amd64"}, "pe"},
		{"unsupported host", buildplan.Target{OS: "freebsd", Arch: "amd64"}, buildplan.Target{OS: "linux", Arch: "amd64"}, "elf"},
	} {
		t.Run(test.name, func(t *testing.T) {
			profile, err := DefaultZergProfile(core, test.native)
			if err != nil {
				t.Fatal(err)
			}
			if profile.Metadata.Name != DefaultZergProfileName || profile.Target != test.want ||
				profile.Core.Name != core.Reference.Name || profile.Core.Version != core.Reference.Version ||
				profile.Core.Digest != core.Reference.Digest || profile.CoreOutput.Container != test.container ||
				profile.FinalOutput.Artifact.Container != test.container || profile.CoreOutput.GoBuildMode != "" ||
				len(profile.C2.Endpoints) != 1 || profile.C2.Endpoints[0].Address != "mtls://127.0.0.1:8888" {
				t.Fatalf("shipped Rust profile does not match the core and target: %+v", profile)
			}
			checkShippedProfileYAMLRoundTrip(t, profile)
		})
	}
}

func checkShippedProfileYAMLRoundTrip(t *testing.T, profile Profile) {
	t.Helper()
	canonical, err := CanonicalYAML(profile)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(canonical)
	if err != nil {
		t.Fatalf("shipped Rust profile failed canonical round trip: %v", err)
	}
	if !reflect.DeepEqual(parsed, profile) {
		t.Fatalf("canonical round trip changed the profile: got %+v, want %+v", parsed, profile)
	}
}
