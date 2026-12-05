package profile

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"

	buildcatalog "github.com/bishopfox/sliver/server/build/catalog"
	buildplan "github.com/bishopfox/sliver/server/build/plan"
)

// DefaultZergProfileName is the name of the shipped Rust mTLS profile.
const DefaultZergProfileName = "zerg"

//go:embed builtin/zerg.yaml
var defaultZergProfileYAML []byte

// DefaultZergProfile fills the shipped profile with the current
// immutable core reference. It prefers the server's native target and falls
// back to Linux/amd64 when the core cannot build for that host. The YAML is
// embedded in the server, while the Rust compiler remains an external tool.
func DefaultZergProfile(core buildcatalog.Snapshot, native buildplan.Target) (Profile, error) {
	if core.Kind != "CoreSpec" || core.Core == nil || core.Reference.Name != "builtin/zerg" ||
		core.Core.Executor.ID != "zerg-rust-v3" {
		return Profile{}, errors.New("the shipped Zerg core is unavailable")
	}
	profile, err := Parse(defaultZergProfileYAML)
	if err != nil {
		return Profile{}, fmt.Errorf("parse shipped Zerg profile: %w", err)
	}
	for _, target := range []buildplan.Target{native, {OS: "linux", Arch: "amd64"}} {
		capability := zergDefaultCapabilityForTarget(core.Core.Capabilities, target)
		if capability == nil {
			continue
		}
		profile.Target = target
		profile.Core = buildplan.Reference{
			Name: core.Reference.Name, Version: core.Reference.Version, Digest: core.Reference.Digest,
		}
		artifact := capability.Output.Artifact
		profile.CoreOutput = Artifact{Kind: artifact.Kind, Container: artifact.Container,
			GoBuildMode: artifact.GoBuildMode, EntrySymbols: append([]string(nil), artifact.EntrySymbols...)}
		profile.FinalOutput.Artifact = profile.CoreOutput
		if err := profile.Validate(); err != nil {
			return Profile{}, fmt.Errorf("validate shipped Zerg profile: %w", err)
		}
		return profile, nil
	}
	return Profile{}, errors.New("the shipped Zerg core has no supported default target")
}

func zergDefaultCapabilityForTarget(capabilities []buildcatalog.CoreCapability, target buildplan.Target) *buildcatalog.CoreCapability {
	for i := range capabilities {
		capability := &capabilities[i]
		if capability.Mode != "session" || !slices.Contains(capability.Protocols, "mtls") ||
			capability.Toolchain.Driver != "rust" || capability.Output.Artifact.Kind != "executable" ||
			!slices.Contains(capability.Output.OperatorFormats, "exe") {
			continue
		}
		for _, candidate := range capability.Targets {
			if candidate.OS == target.OS && candidate.Arch == target.Arch {
				return capability
			}
		}
	}
	return nil
}
