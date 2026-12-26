package packages

import (
	"path/filepath"
	"testing"
)

func TestPackageDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "packages")
	for _, name := range []string{"", ".", "..", string(filepath.Separator), filepath.Join("nested", "child") + string(filepath.Separator) + ".."} {
		if dir, err := PackageDir(root, name); err == nil {
			t.Errorf("PackageDir(%q) = %q, want rejection", name, dir)
		}
	}
	for _, name := range []string{"package", "package with spaces", "héllo", ".hidden", filepath.Join("nested", "package")} {
		want := filepath.Join(root, filepath.Base(name))
		if dir, err := PackageDir(root, name); err != nil || dir != want {
			t.Errorf("PackageDir(%q) = %q, %v; want %q", name, dir, err, want)
		}
	}
}
