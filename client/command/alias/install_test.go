package alias

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bishopfox/sliver/client/assets"
	"github.com/bishopfox/sliver/client/console"
	"github.com/spf13/cobra"
)

func aliasInstallFixture(t *testing.T, name, content string, archive bool) string {
	t.Helper()
	manifest, err := json.Marshal(&AliasManifest{
		Name: "Test alias", CommandName: name, Help: "Test alias",
		Files: []*AliasFile{{OS: "windows", Arch: "amd64", Path: "payload.bin"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := []struct{ name, content string }{{ManifestFileName, string(manifest)}, {"payload.bin", content}}
	if !archive {
		for _, file := range files {
			if err := os.WriteFile(filepath.Join(dir, file.name), []byte(file.content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	path := filepath.Join(dir, "alias.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range files {
		if err := tw.WriteHeader(&tar.Header{Name: file.name, Mode: 0o600, Size: int64(len(file.content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(file.content)); err != nil {
			t.Fatal(err)
		}
	}
	for _, close := range []func() error{tw.Close, gz.Close, f.Close} {
		if err := close(); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func setupAliasInstallTest(t *testing.T) (string, *console.SliverClient, []string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("SLIVER_CLIENT_ROOT_DIR", root)
	con := console.NewConsole(false)
	commands := func() *cobra.Command { return &cobra.Command{Use: "test"} }
	if err := console.StartClient(con, nil, nil, nil, commands, commands, false, ""); err != nil {
		t.Fatal(err)
	}
	markers := []string{filepath.Join(root, "keep.txt"), filepath.Join(assets.GetAliasesDir(), "keep.txt")}
	for _, marker := range markers {
		if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, con, markers
}

func assertAliasClientState(t *testing.T, markers []string) {
	t.Helper()
	for _, marker := range markers {
		if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
			t.Fatalf("client state changed: %s: %q, %v", marker, data, err)
		}
	}
}

func TestAliasInstallAndRemovePreserveClientState(t *testing.T) {
	for _, archive := range []bool{false, true} {
		kind := "directory"
		if archive {
			kind = "archive"
		}
		for _, name := range []string{".", "..", "safe alias"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				root, con, markers := setupAliasInstallTest(t)
				AliasesInstallCmd(&cobra.Command{}, con, []string{aliasInstallFixture(t, name, "first", archive)})
				original := loadedAliases
				loadedAliases = map[string]*loadedAlias{name: {}}
				t.Cleanup(func() { loadedAliases = original })
				if name == "safe alias" {
					packageDir := filepath.Join(root, "aliases", name)
					want := "first"
					if archive {
						AliasesInstallCmd(&cobra.Command{}, con, []string{aliasInstallFixture(t, name, "updated", true)})
						want = "updated"
					}
					if data, err := os.ReadFile(filepath.Join(packageDir, "payload.bin")); err != nil || string(data) != want {
						t.Fatalf("installed payload = %q, %v; want %q", data, err, want)
					}
					if err := RemoveAliasByCommandName(name, nil); err != nil {
						t.Fatal(err)
					}
					if _, err := os.Stat(packageDir); !os.IsNotExist(err) {
						t.Fatalf("package was not removed: %v", err)
					}
				} else if err := RemoveAliasByCommandName(name, nil); err == nil {
					t.Fatal("unsafe removal succeeded")
				}
				assertAliasClientState(t, markers)
			})
		}
	}
}
