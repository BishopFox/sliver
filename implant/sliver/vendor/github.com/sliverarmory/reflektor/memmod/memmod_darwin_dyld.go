//go:build darwin && !ios && (amd64 || arm64)

package memmod

const (
	dyldJITMakeMachOFileSymbol    = "__ZN5dyld416JustInTimeLoader4makeERNS_12RuntimeStateEPKN5dyld39MachOFileEPKcRKNS_6FileIDEybbbtPKN6mach_o6LayoutE"
	dyldJITMakeUnsafeHeaderSymbol = "__ZN5dyld416JustInTimeLoader4makeERNS_12RuntimeStateEPKN6mach_o12UnsafeHeaderEPKcRKNS_6FileIDEybbbt"
)

// dyldJITMake retains the ABI with the resolved address. Both header types
// refer directly to the mapped Mach-O header; the UnsafeHeader signature
// observed on macOS 27.3 omits the legacy trailing Layout pointer.
type dyldJITMake struct {
	address   uintptr
	hasLayout bool
}

func resolveDyldJITMake(base uintptr, slide uint64, diskPath string) dyldJITMake {
	candidates := [...]struct {
		symbol    string
		hasLayout bool
	}{
		{dyldJITMakeMachOFileSymbol, true},
		{dyldJITMakeUnsafeHeaderSymbol, false},
	}
	// Prefer any supported symbol in the running image over a disk fallback.
	// Do not use substring matching: another overload can have a different ABI.
	for _, candidate := range candidates {
		if address := findSymbol(base, candidate.symbol, slide); address != 0 {
			return dyldJITMake{address: address, hasLayout: candidate.hasLayout}
		}
	}
	if diskPath != "" {
		for _, candidate := range candidates {
			if address := findSymbolInMachOFile(diskPath, candidate.symbol, slide); address != 0 {
				return dyldJITMake{address: address, hasLayout: candidate.hasLayout}
			}
		}
	}
	return dyldJITMake{}
}

func (make dyldJITMake) call(state, image, path, fileID uintptr) uintptr {
	// Shared arguments: state, mapped header, path, FileID::none, slice offset,
	// will-never-unload=false, leave-mapped=true, overrides-cache=false, index=0.
	if make.hasLayout {
		return call10(make.address, state, image, path, fileID, 0, 0, 1, 0, 0, 0)
	}
	return call9(make.address, state, image, path, fileID, 0, 0, 1, 0, 0)
}
