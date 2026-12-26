package extensions

import (
	"archive/tar"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/client/assets"
	"github.com/bishopfox/sliver/client/console"
	"github.com/klauspost/compress/gzip"
	"github.com/spf13/cobra"
)

type installArchiveMember struct {
	name string
	data []byte
}

const installTestManifest = `{
	"name": "Test Extension",
	"package_name": "test-extension",
	"version": "v1.0.0",
	"commands": [{
		"command_name": "test-command",
		"help": "test command",
		"files": [{"os": "windows", "arch": "amd64", "path": "foo/test.dll"}]
	}]
}`

func writeInstallArchive(t *testing.T, prefix string, members ...installArchiveMember) string {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), "extension.tar.gz")
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gzipWriter := gzip.NewWriter(archive)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, member := range members {
		header := &tar.Header{
			Name:     prefix + member.name,
			Mode:     0o600,
			Size:     int64(len(member.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write(member.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return archivePath
}

func testInstallConsole(t *testing.T) *console.SliverClient {
	t.Helper()
	con := console.NewConsole(false)
	emptyCommands := func() *cobra.Command { return &cobra.Command{Use: "test"} }
	if err := console.StartClient(
		con, nil, nil, nil, emptyCommands, emptyCommands, false, "",
	); err != nil {
		t.Fatal(err)
	}
	return con
}

func TestInstallFromDirAcceptsPrefixedAndUnprefixedArchives(t *testing.T) {
	for _, prefix := range []string{"./", ""} {
		name := "unprefixed"
		if prefix != "" {
			name = "prefixed"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("SLIVER_CLIENT_ROOT_DIR", t.TempDir())
			archivePath := writeInstallArchive(t, prefix,
				installArchiveMember{name: ManifestFileName, data: []byte(installTestManifest)},
				installArchiveMember{name: "foo/test.dll", data: []byte("extension data")},
			)

			if err := InstallFromDir(archivePath, false, testInstallConsole(t), true); err != nil {
				t.Fatal(err)
			}
			installRoot := filepath.Join(assets.GetExtensionsDir(), "test-extension")
			if _, err := os.Stat(filepath.Join(installRoot, ManifestFileName)); err != nil {
				t.Fatalf("installed manifest: %v", err)
			}
			artifact, err := os.ReadFile(filepath.Join(installRoot, "foo", "test.dll"))
			if err != nil {
				t.Fatalf("installed artifact: %v", err)
			}
			if string(artifact) != "extension data" {
				t.Fatalf("artifact data = %q", artifact)
			}
		})
	}
}

func TestInstallFromDirReturnsMissingManifest(t *testing.T) {
	t.Setenv("SLIVER_CLIENT_ROOT_DIR", t.TempDir())
	archivePath := writeInstallArchive(t, "./",
		installArchiveMember{name: "foo/test.dll", data: []byte("extension data")},
	)
	err := InstallFromDir(archivePath, false, testInstallConsole(t), true)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want fs.ErrNotExist", err)
	}
}

func TestInstallFromDirReturnsMissingArtifactAndCleansUp(t *testing.T) {
	t.Setenv("SLIVER_CLIENT_ROOT_DIR", t.TempDir())
	archivePath := writeInstallArchive(t, "./",
		installArchiveMember{name: ManifestFileName, data: []byte(installTestManifest)},
	)
	err := InstallFromDir(archivePath, false, testInstallConsole(t), true)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want fs.ErrNotExist", err)
	}
	installRoot := filepath.Join(assets.GetExtensionsDir(), "test-extension")
	if _, err := os.Stat(installRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("install directory was not cleaned up: %v", err)
	}
}

func TestExtensionInstallRejectsUnsafePackageDirectory(t *testing.T) {
	for _, name := range []string{".", ".."} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("SLIVER_CLIENT_ROOT_DIR", root)
			con := testInstallConsole(t)
			markers := []string{filepath.Join(root, "keep.txt"), filepath.Join(assets.GetExtensionsDir(), "keep.txt")}
			for _, marker := range markers {
				if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			manifest := strings.Replace(installTestManifest, "test-extension", name, 1)
			archivePath := writeInstallArchive(t, "./",
				installArchiveMember{name: ManifestFileName, data: []byte(manifest)},
				installArchiveMember{name: "foo/test.dll", data: []byte("payload")},
			)
			if err := InstallFromDir(archivePath, false, con, true); err == nil {
				t.Fatal("unsafe installation succeeded")
			}
			original := loadedExtensions
			loadedExtensions = map[string]*ExtCommand{name: {CommandName: name}}
			t.Cleanup(func() { loadedExtensions = original })
			if err := RemoveExtensionByCommandName(name, nil); err == nil {
				t.Fatal("unsafe removal succeeded")
			}
			for _, marker := range markers {
				if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
					t.Fatalf("client state changed: %s: %q, %v", marker, data, err)
				}
			}
		})
	}
}
