package aitools

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type packageArtifactPathCase struct {
	name string
	path string
	want string
}

func validPackageArtifactPaths() []packageArtifactPathCase {
	return []packageArtifactPathCase{
		{name: "local", path: "payload.bin", want: "payload.bin"},
		{name: "subdirectory", path: "sub/payload.bin", want: "sub/payload.bin"},
		{name: "legacy root marker", path: "/sub/payload.bin", want: "sub/payload.bin"},
		{name: "backslash separators", path: `sub\payload.bin`, want: "sub/payload.bin"},
		{name: "backslash root marker", path: `\sub\payload.bin`, want: "sub/payload.bin"},
		{name: "dot components", path: "./sub/./payload.bin", want: "sub/payload.bin"},
		{name: "repeated internal separators", path: "sub///payload.bin", want: "sub/payload.bin"},
	}
}

func invalidPackageArtifactPaths() []packageArtifactPathCase {
	return []packageArtifactPathCase{
		{name: "empty", path: ""},
		{name: "root only", path: "/"},
		{name: "backslash root only", path: `\`},
		{name: "dot only", path: "."},
		{name: "parent traversal", path: "../outside.bin"},
		{name: "embedded parent", path: "sub/../payload.bin"},
		{name: "backslash traversal", path: `..\outside.bin`},
		{name: "embedded backslash parent", path: `sub\..\payload.bin`},
		{name: "mixed traversal", path: `sub/..\outside.bin`},
		{name: "rooted traversal", path: "/../outside.bin"},
		{name: "UNC", path: `\\server\share\payload.bin`},
		{name: "slash UNC", path: "//server/share/payload.bin"},
		{name: "mixed UNC", path: `/\server/share/payload.bin`},
		{name: "drive absolute", path: `C:\payload.bin`},
		{name: "drive relative", path: "C:payload.bin"},
		{name: "alternate stream", path: "payload.bin:stream"},
		{name: "NUL", path: "payload\x00.bin"},
	}
}

func TestNormalizePackageArtifactPath(t *testing.T) {
	for _, test := range validPackageArtifactPaths() {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizePackageArtifactPath(test.path)
			if err != nil || got != test.want {
				t.Fatalf("normalize %q = %q, %v; want %q", test.path, got, err, test.want)
			}
		})
	}
	for _, test := range invalidPackageArtifactPaths() {
		t.Run(test.name, func(t *testing.T) {
			if got, err := normalizePackageArtifactPath(test.path); err == nil {
				t.Fatalf("normalize %q accepted as %q", test.path, got)
			}
		})
	}
}

func TestPackageManifestArtifactPaths(t *testing.T) {
	for _, kind := range []string{"alias", "extension", "legacy extension"} {
		t.Run(kind, func(t *testing.T) {
			for _, test := range validPackageArtifactPaths() {
				t.Run(test.name, func(t *testing.T) {
					got, err := parsedPackageTestPath(kind, packageTestManifest(t, kind, test.path))
					if err != nil || got != test.want {
						t.Fatalf("manifest path %q = %q, %v; want %q", test.path, got, err, test.want)
					}
				})
			}
			for _, test := range invalidPackageArtifactPaths() {
				t.Run(test.name, func(t *testing.T) {
					if got, err := parsedPackageTestPath(kind, packageTestManifest(t, kind, test.path)); err == nil {
						t.Fatalf("manifest accepted path %q as %q", test.path, got)
					}
				})
			}
		})
	}
}

func TestPackageFileOperations(t *testing.T) {
	root, _ := newPackageFileFixture(t)
	assertPackageFileAccess(t, root, "data/payload.bin", true)
	for _, path := range []string{"../outside/payload.bin", "/data/payload.bin", "data/../data/payload.bin", "missing.bin"} {
		t.Run(path, func(t *testing.T) {
			assertPackageFileAccess(t, root, path, false)
		})
	}
	t.Run("missing package root", func(t *testing.T) {
		assertPackageFileAccess(t, "", "data/payload.bin", false)
	})
}

func TestPackageArtifactSymlinks(t *testing.T) {
	tests := []struct {
		name    string
		link    string
		target  string
		path    string
		allowed bool
	}{
		{name: "internal file", link: "linked.bin", target: "data/payload.bin", path: "linked.bin", allowed: true},
		{name: "internal directory", link: "linked", target: "data", path: "linked/payload.bin", allowed: true},
		{name: "escaping file", link: "linked.bin", target: "../outside/payload.bin", path: "linked.bin"},
		{name: "escaping directory", link: "linked", target: "../outside", path: "linked/payload.bin"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root, _ := newPackageFileFixture(t)
			makePackageTestSymlink(t, test.target, filepath.Join(root, test.link))
			assertPackageFileAccess(t, root, test.path, test.allowed)
			for _, kind := range []string{"alias", "extension"} {
				_, err := packageTestArtifact(kind, root, test.path)
				if (err == nil) != test.allowed {
					t.Errorf("%s artifact check = %v; allowed = %v", kind, err, test.allowed)
				}
			}
		})
	}
}

func TestPackageArtifactsRequireRegularFiles(t *testing.T) {
	root, _ := newPackageFileFixture(t)
	for _, kind := range []string{"alias", "extension"} {
		t.Run(kind, func(t *testing.T) {
			if _, err := packageTestArtifact(kind, root, "data/payload.bin"); err != nil {
				t.Fatalf("regular artifact rejected: %v", err)
			}
			if _, err := packageTestArtifact(kind, root, "data"); err == nil {
				t.Fatal("artifact directory accepted")
			}
		})
	}
}

func TestPackageArtifactReadRejectsSymlinkSwap(t *testing.T) {
	for _, kind := range []string{"alias", "extension"} {
		t.Run(kind, func(t *testing.T) {
			root, outside := newPackageFileFixture(t)
			const artifact = "data/payload.bin"
			if _, err := packageTestArtifact(kind, root, artifact); err != nil {
				t.Fatalf("initial artifact check: %v", err)
			}
			path := filepath.Join(root, filepath.FromSlash(artifact))
			if err := os.Remove(path); err != nil {
				t.Fatalf("remove checked artifact: %v", err)
			}
			makePackageTestSymlink(t, outside, path)
			if data, err := readPackageFile(root, artifact); err == nil {
				t.Fatalf("read escaped after artifact check: %q", data)
			}
		})
	}
}

func TestPackageManifestReadsConfined(t *testing.T) {
	for _, kind := range []string{"alias", "extension", "legacy extension"} {
		t.Run(kind, func(t *testing.T) {
			for _, mode := range []string{"regular", "internal symlink", "escaping symlink"} {
				t.Run(mode, func(t *testing.T) {
					root, _ := newPackageFileFixture(t)
					manifestPath := filepath.Join(root, "manifest.json")
					data := packageTestManifest(t, kind, "data/payload.bin")
					preparePackageTestManifest(t, root, manifestPath, mode, data)
					err := loadPackageTestManifest(kind, manifestPath)
					if (err == nil) != (mode != "escaping symlink") {
						t.Fatalf("load %s manifest: %v", mode, err)
					}
				})
			}
		})
	}
}

func TestPackageRootSymlinkCannotEscapeStore(t *testing.T) {
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	writePackageTestFile(t, filepath.Join(outside, "payload.bin"), []byte("outside canary"))
	store := filepath.Join(parent, "store")
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(store, "package")
	makePackageTestSymlink(t, "../outside", root)
	assertPackageFileAccess(t, root, "payload.bin", false)
	for _, kind := range []string{"alias", "extension", "legacy extension"} {
		t.Run(kind, func(t *testing.T) {
			writePackageTestFile(t, filepath.Join(outside, "manifest.json"), packageTestManifest(t, kind, "payload.bin"))
			if err := loadPackageTestManifest(kind, filepath.Join(root, "manifest.json")); err == nil {
				t.Fatal("manifest loaded through escaping package root symlink")
			}
		})
	}
}

func newPackageFileFixture(t *testing.T) (string, string) {
	t.Helper()
	parent := t.TempDir()
	root := filepath.Join(parent, "package")
	outside := filepath.Join(parent, "outside", "payload.bin")
	writePackageTestFile(t, filepath.Join(root, "data", "payload.bin"), []byte("package payload"))
	writePackageTestFile(t, outside, []byte("outside canary"))
	return root, outside
}

func assertPackageFileAccess(t *testing.T, root, path string, allowed bool) {
	t.Helper()
	data, readErr := readPackageFile(root, path)
	info, statErr := statPackageFile(root, path)
	if !allowed {
		if readErr == nil || statErr == nil {
			t.Fatalf("unsafe path %q: read error = %v, stat error = %v", path, readErr, statErr)
		}
		return
	}
	if readErr != nil || statErr != nil {
		t.Fatalf("read/stat %q: %v / %v", path, readErr, statErr)
	}
	if !bytes.Equal(data, []byte("package payload")) || !info.Mode().IsRegular() {
		t.Fatalf("unexpected package file %q: data %q, mode %v", path, data, info.Mode())
	}
}

func writePackageTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func makePackageTestSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(filepath.FromSlash(target), path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatalf("create symlink: %v", err)
	}
}

func packageTestManifest(t *testing.T, kind, path string) []byte {
	t.Helper()
	command := &aiExtensionCommand{
		CommandName: "fixture", Help: "Package file test", Entrypoint: "go",
		Files: []*aiExtensionFile{{OS: "linux", Arch: "amd64", Path: path}},
	}
	var data []byte
	var err error
	switch kind {
	case "alias":
		data, err = json.Marshal(&aiAliasManifest{
			Name: "fixture", CommandName: "fixture", Help: "Package file test",
			Files: []*aiAliasFile{{OS: "linux", Arch: "amd64", Path: path}},
		})
	case "legacy extension":
		data, err = json.Marshal(&aiLegacyExtensionManifest{
			Name: "fixture", CommandName: command.CommandName, Help: command.Help,
			Entrypoint: command.Entrypoint, Files: command.Files,
		})
	default:
		data, err = json.Marshal(&aiExtensionManifest{Name: "fixture", ExtCommand: []*aiExtensionCommand{command}})
	}
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return data
}

func parsedPackageTestPath(kind string, data []byte) (string, error) {
	if kind == "alias" {
		manifest, err := parseAIAliasManifest(data)
		if err != nil {
			return "", err
		}
		return manifest.Files[0].Path, nil
	}
	manifest, err := parseAIExtensionManifest(data)
	if err != nil {
		return "", err
	}
	return manifest.ExtCommand[0].Files[0].Path, nil
}

func packageTestArtifact(kind, root, path string) (string, error) {
	if kind == "alias" {
		manifest := &aiAliasManifest{
			RootPath: root, Files: []*aiAliasFile{{OS: "linux", Arch: "amd64", Path: path}},
		}
		artifactPath, _, err := manifest.artifactForTarget("linux", "amd64")
		return artifactPath, err
	}
	command := &aiExtensionCommand{
		Manifest: &aiExtensionManifest{RootPath: root},
		Files:    []*aiExtensionFile{{OS: "linux", Arch: "amd64", Path: path}},
	}
	artifactPath, _, err := command.artifactForTarget("linux", "amd64")
	return artifactPath, err
}

func loadPackageTestManifest(kind, path string) error {
	if kind == "alias" {
		_, err := loadAIAliasManifest(path)
		return err
	}
	_, err := loadAIExtensionManifest(path)
	return err
}

func preparePackageTestManifest(t *testing.T, root, manifestPath, mode string, data []byte) {
	t.Helper()
	switch mode {
	case "internal symlink":
		writePackageTestFile(t, filepath.Join(root, "manifests", "source.json"), data)
		makePackageTestSymlink(t, "manifests/source.json", manifestPath)
	case "escaping symlink":
		writePackageTestFile(t, filepath.Join(filepath.Dir(root), "outside", "manifest.json"), data)
		makePackageTestSymlink(t, "../outside/manifest.json", manifestPath)
	default:
		writePackageTestFile(t, manifestPath, data)
	}
}
