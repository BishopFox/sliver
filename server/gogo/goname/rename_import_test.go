package goname

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenameImportBasic(t *testing.T) {
	fixture := filepath.Join("testdata", "rename-import", "basic")
	tmp := t.TempDir()
	if err := copyDir(fixture, tmp); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}

	result, err := RenameImport(tmp, "foo/bar", "acme/corp")
	if err != nil {
		t.Fatalf("RenameImport: %v", err)
	}

	if result.OldImportPrefix != "foo/bar" {
		t.Fatalf("old prefix mismatch: %s", result.OldImportPrefix)
	}
	if result.NewImportPrefix != "acme/corp" {
		t.Fatalf("new prefix mismatch: %s", result.NewImportPrefix)
	}
	if result.FilesUpdated != 2 {
		t.Fatalf("files updated mismatch: %d", result.FilesUpdated)
	}
	if result.ImportsUpdated != 4 {
		t.Fatalf("imports updated mismatch: %d", result.ImportsUpdated)
	}

	mainImports := importPaths(t, filepath.Join(tmp, "main.go"))
	for _, want := range []string{"acme/corp", "acme/corp/baz", "acme/corp/qux", "foo/barista", "other/pkg"} {
		if !mainImports[want] {
			t.Fatalf("main.go missing import: %s", want)
		}
	}
	if mainImports["foo/bar"] || mainImports["foo/bar/baz"] || mainImports["foo/bar/qux"] {
		t.Fatalf("main.go still references old prefix")
	}

	barImports := importPaths(t, filepath.Join(tmp, "acme", "corp", "bar.go"))
	if !barImports["acme/corp/baz"] {
		t.Fatalf("bar.go import not updated")
	}

	if _, err := os.Stat(filepath.Join(tmp, "foo", "bar")); !os.IsNotExist(err) {
		t.Fatalf("expected foo/bar to be renamed")
	}

	vendorImports := importPaths(t, filepath.Join(tmp, "vendor", "foo", "bar", "vendor.go"))
	if !vendorImports["foo/bar/baz"] {
		t.Fatalf("vendor import should remain unchanged")
	}

	hiddenImports := importPaths(t, filepath.Join(tmp, ".hidden", "hidden.go"))
	if !hiddenImports["foo/bar/baz"] {
		t.Fatalf("hidden import should remain unchanged")
	}

	mainBytes, err := os.ReadFile(filepath.Join(tmp, "main.go"))
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if !strings.Contains(string(mainBytes), "const example = \"foo/bar/baz\"") {
		t.Fatalf("string literal should remain unchanged")
	}
}

func TestRenameImportDifferentPackageDepths(t *testing.T) {
	const module = "github.com/google/gvisor"
	for _, tc := range []struct {
		name, oldPackage, newPackage string
	}{
		{"shorter destination", "implant/sliver/source", "runc/cgroup"},
		{"longer destination", "runc/cgroup", "implant/sliver/source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			oldDir := filepath.Join(root, filepath.FromSlash(tc.oldPackage))
			newDir := filepath.Join(root, filepath.FromSlash(tc.newPackage))
			if err := os.MkdirAll(oldDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(oldDir, "core.go"), []byte("package core\n"), 0600); err != nil {
				t.Fatal(err)
			}
			oldImport := module + "/" + tc.oldPackage
			newImport := module + "/" + tc.newPackage
			mainFile := filepath.Join(root, "main.go")
			if err := os.WriteFile(mainFile, []byte("package main\nimport _ \""+oldImport+"\"\n"), 0600); err != nil {
				t.Fatal(err)
			}

			if _, err := RenameImport(root, oldImport, newImport); err != nil {
				t.Fatalf("RenameImport: %v", err)
			}
			if _, err := os.Stat(filepath.Join(newDir, "core.go")); err != nil {
				t.Fatalf("rewritten import has no source at %s: %v", newDir, err)
			}
			if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
				t.Fatalf("old package directory remains: %v", err)
			}
			if !importPaths(t, mainFile)[newImport] {
				t.Fatalf("import was not rewritten to %s", newImport)
			}
		})
	}
}

func TestRenameImportNoChanges(t *testing.T) {
	fixture := filepath.Join("testdata", "rename-import", "basic")
	tmp := t.TempDir()
	if err := copyDir(fixture, tmp); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}

	_, err := RenameImport(tmp, "missing/prefix", "acme/corp")
	if err == nil {
		t.Fatalf("expected error for missing prefix")
	}
}

func TestRenameImportInvalidArgs(t *testing.T) {
	_, err := RenameImport(t.TempDir(), "", "acme/corp")
	if err == nil {
		t.Fatalf("expected error for empty old prefix")
	}
	_, err = RenameImport(t.TempDir(), "foo/bar", "")
	if err == nil {
		t.Fatalf("expected error for empty new prefix")
	}
}
