package generate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/bishopfox/sliver/server/build/core/workspace"
	"github.com/bishopfox/sliver/server/gogo"
)

const garbleReflectionTableMode = "encoded"

type garbleSourceProvenance struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type garbleBuildProvenance struct {
	Version             int                      `json:"version"`
	Seed                string                   `json:"seed"`
	GarbleVersion       string                   `json:"garble_version"`
	GarbleSHA256        string                   `json:"garble_sha256"`
	ReflectionTableMode string                   `json:"reflection_table_mode"`
	ToolchainIdentity   string                   `json:"toolchain_identity"`
	Sources             []garbleSourceProvenance `json:"sources"`
}

func prepareGarbleBuild(config *gogo.GoConfig) error {
	if !config.Obfuscation {
		return nil
	}
	seed := os.Getenv("SLIVER_GARBLE_SEED")
	if seed == "" {
		seed = config.GarbleSeed
	}
	if seed == "" || seed == "random" {
		seedBytes := make([]byte, 8)
		if _, err := rand.Read(seedBytes); err != nil {
			return fmt.Errorf("generate garble seed: %w", err)
		}
		seed = base64.RawStdEncoding.EncodeToString(seedBytes)
	}
	decoded, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(seed, "="))
	if err != nil {
		return fmt.Errorf("invalid garble seed: %w", err)
	}
	if len(decoded) < 8 {
		return fmt.Errorf("garble seed decodes to %d bytes, need at least 8", len(decoded))
	}
	config.GarbleSeed = seed
	return nil
}

func recordGarbleBuild(project *workspace.Workspace, config *gogo.GoConfig) error {
	if !config.Obfuscation {
		return nil
	}
	garbleTool := filepath.Join(config.GOROOT, "bin", "garble")
	if runtime.GOOS == "windows" {
		garbleTool += ".exe"
	}
	command := exec.Command(garbleTool, "version")
	command.Env = append(os.Environ(), "GOROOT="+config.GOROOT)
	version, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("query garble version: %w: %s", err, version)
	}
	toolBytes, err := os.ReadFile(garbleTool)
	if err != nil {
		return fmt.Errorf("read garble tool: %w", err)
	}
	toolDigest := sha256.Sum256(toolBytes)
	manifest := garbleBuildProvenance{
		Version: 1, Seed: config.GarbleSeed, GarbleVersion: strings.TrimSpace(string(version)),
		GarbleSHA256: hex.EncodeToString(toolDigest[:]), ReflectionTableMode: garbleReflectionTableMode,
		ToolchainIdentity: sliverToolchainIdentity(), Sources: []garbleSourceProvenance{},
	}
	err = filepath.WalkDir(project.SourceDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(contents)
		relative, err := filepath.Rel(project.SourceDir, path)
		if err != nil {
			return err
		}
		manifest.Sources = append(manifest.Sources, garbleSourceProvenance{
			Path: filepath.ToSlash(relative), SHA256: hex.EncodeToString(digest[:]),
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("hash generated source: %w", err)
	}
	slices.SortFunc(manifest.Sources, func(left, right garbleSourceProvenance) int {
		return strings.Compare(left.Path, right.Path)
	})
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode garble provenance: %w", err)
	}
	if _, err := project.WriteInput("garble-provenance.json", append(data, '\n')); err != nil {
		return fmt.Errorf("write garble provenance: %w", err)
	}
	return nil
}
