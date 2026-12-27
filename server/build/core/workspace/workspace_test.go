package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

func TestWorkspaceCopiesLiteralSourceAndPrivateInputs(t *testing.T) {
	appDir := t.TempDir()
	first, err := New(appDir, "linux", "amd64", "example")
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, first)
	second, err := New(appDir, "linux", "amd64", "example")
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, second)
	if first.Root == second.Root {
		t.Fatal("concurrent builds received the same workspace")
	}
	if !strings.HasPrefix(first.Root, filepath.Join(appDir, "slivers", "linux", "amd64", "example")) {
		t.Fatalf("unexpected workspace root %q", first.Root)
	}

	source := fstest.MapFS{
		"main.go":           &fstest.MapFile{Data: []byte(`package main // {{ .Value }}`)},
		"nested/config.txt": &fstest.MapFile{Data: []byte("contents")},
	}
	if err := first.CopySource(source); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(first.SourceDir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `package main // {{ .Value }}` {
		t.Fatalf("source was processed during copy: %q", data)
	}
	if err := first.CopyMagefiles(fstest.MapFS{"magefile.go": &fstest.MapFile{Data: []byte("package main")}}); err != nil {
		t.Fatal(err)
	}
	checkPrivateInput(t, first)
	if err := first.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.Root); !os.IsNotExist(err) {
		t.Fatalf("workspace remains after cleanup: %v", err)
	}
	if _, err := os.Stat(second.Root); err != nil {
		t.Fatalf("cleanup removed another build: %v", err)
	}
}

func checkPrivateInput(t *testing.T, work *Workspace) {
	t.Helper()
	materialPath, err := work.WriteInput("material.json", []byte(`{"secret":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(materialPath)
	if err != nil {
		t.Fatal(err)
	}
	// Windows maps file attributes to FileMode without POSIX permission bits.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("material mode = %o", info.Mode().Perm())
	}
	if _, err := work.WriteInput("material.json", []byte("replacement")); err == nil {
		t.Fatal("duplicate input file overwrote secret material")
	}
}

func cleanWorkspace(t *testing.T, work *Workspace) {
	t.Helper()
	t.Cleanup(func() {
		if err := work.Remove(); err != nil {
			t.Errorf("remove workspace: %v", err)
		}
	})
}

func TestWorkspaceCopyRejectsPortablePathCollisions(t *testing.T) {
	for _, source := range []fstest.MapFS{
		{"File.go": &fstest.MapFile{Data: []byte("a")}, "file.go": &fstest.MapFile{Data: []byte("b")}},
		{"caf\u00e9/a.go": &fstest.MapFile{Data: []byte("a")}, "cafe\u0301/b.go": &fstest.MapFile{Data: []byte("b")}},
		{"Stra\u00dfe/a.go": &fstest.MapFile{Data: []byte("a")}, "STRASSE/b.go": &fstest.MapFile{Data: []byte("b")}},
	} {
		work, err := New(t.TempDir(), "linux", "amd64", "collision")
		if err != nil {
			t.Fatal(err)
		}
		if err := work.CopySource(source); err == nil {
			t.Errorf("copied source with platform-colliding paths: %#v", source)
		}
		if err := work.Remove(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkspaceRejectsUnsafeNamesAndSourceLinks(t *testing.T) {
	appDir := t.TempDir()
	for _, name := range []string{"..", "../escape", "C:drive", "name/other"} {
		if _, err := New(appDir, "linux", "amd64", name); err == nil {
			t.Errorf("accepted unsafe name %q", name)
		}
	}
	for _, name := range []string{".hidden", "name.", "CON"} {
		portable, err := New(appDir, "linux", "amd64", name)
		if err != nil {
			t.Errorf("rejected legacy name %q: %v", name, err)
			continue
		}
		if !strings.Contains(portable.Root, string(filepath.Separator)+"name-") {
			t.Errorf("legacy name %q did not get a portable directory: %q", name, portable.Root)
		}
		_ = portable.Remove()
	}
	workspace, err := New(appDir, "linux", "amd64", "safe")
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, workspace)
	if err := workspace.CopySource(fstest.MapFS{"link": &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("target")}}); err == nil {
		t.Fatal("copied a source symlink")
	}
	if _, err := workspace.WriteInput("../outside", []byte("secret")); err == nil {
		t.Fatal("accepted a traversing input name")
	}
}

func TestWorkspaceRejectsReplacedSourceDirectory(t *testing.T) {
	workspace, err := New(t.TempDir(), "linux", "amd64", "safe")
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, workspace)
	outside := t.TempDir()
	if err := os.Remove(workspace.SourceDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, workspace.SourceDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := workspace.CopySource(fstest.MapFS{"main.go": &fstest.MapFile{Data: []byte("source")}}); err == nil {
		t.Fatal("copied source through a replaced destination")
	}
	if _, err := os.Stat(filepath.Join(outside, "main.go")); !os.IsNotExist(err) {
		t.Fatalf("source escaped its workspace: %v", err)
	}
}

func TestRemoveOutputWorkspaceOnlyRemovesMatchingBuild(t *testing.T) {
	appDir := t.TempDir()
	first, err := New(appDir, "linux", "amd64", "example")
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, first)
	second, err := New(appDir, "linux", "amd64", "example")
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, second)
	output := filepath.Join(first.BinDir, "example.elf")
	if err := os.WriteFile(output, []byte("artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		filepath.Join(first.SourceDir, "example.elf"),
		filepath.Join(first.BinDir, "..", "src", "example.elf"),
		filepath.Join(appDir, "builds", "example.elf"),
	} {
		if err := RemoveOutputWorkspace(appDir, "linux", "amd64", "example", bad); err == nil {
			t.Errorf("accepted unrelated output path %q", bad)
		}
	}
	if err := RemoveOutputWorkspace(appDir, "linux", "amd64", "other", output); err == nil {
		t.Fatal("accepted wrong implant name")
	}
	if _, err := os.Stat(first.Root); err != nil {
		t.Fatalf("invalid cleanup removed workspace: %v", err)
	}
	if err := RemoveOutputWorkspace(appDir, "linux", "amd64", "example", output); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.Root); !os.IsNotExist(err) {
		t.Fatalf("matching workspace was not removed: %v", err)
	}
	if _, err := os.Stat(second.Root); err != nil {
		t.Fatalf("cleanup removed another build: %v", err)
	}
}

func TestWindowsWorkspaceUsesHashedNameAndGuardsCleanup(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires a Windows host")
	}
	appDir := t.TempDir()
	name := "zerg-windows-amd64-session-1796068437497678100"
	hash := sha256.Sum256([]byte(name))
	wantNameDir := hex.EncodeToString(hash[:16])
	work, err := New(appDir, "windows", "amd64", name)
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, work)
	if got := filepath.Base(filepath.Dir(work.Root)); got != wantNameDir || len(got) != 32 {
		t.Fatalf("Windows workspace name directory = %q, want 32-character hash %q", got, wantNameDir)
	}
	other, err := New(appDir, "windows", "amd64", name)
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, other)
	output := filepath.Join(work.BinDir, name+".exe")
	if err := os.WriteFile(output, []byte("artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rejected := range []struct {
		os   string
		arch string
		name string
	}{
		{os: "windows", arch: "amd64", name: name + "-other"},
		{os: "windows", arch: "amd64", name: "../escape"},
		{os: "windows", arch: "arm64", name: name},
		{os: "linux", arch: "amd64", name: name},
	} {
		if err := RemoveOutputWorkspace(appDir, rejected.os, rejected.arch, rejected.name, output); err == nil {
			t.Errorf("accepted mismatched cleanup target %+v", rejected)
		}
	}
	if _, err := New(appDir, "windows", "amd64", "../escape"); err == nil {
		t.Fatal("accepted unsafe logical Windows build name")
	}
	if _, err := os.Stat(work.Root); err != nil {
		t.Fatalf("rejected cleanup removed workspace: %v", err)
	}
	if err := RemoveOutputWorkspace(appDir, "windows", "amd64", name, output); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work.Root); !os.IsNotExist(err) {
		t.Fatalf("matching Windows workspace was not removed: %v", err)
	}
	if _, err := os.Stat(other.Root); err != nil {
		t.Fatalf("matching cleanup removed another Windows build: %v", err)
	}
}

func TestUnixHostWindowsTargetRetainsNamedWorkspaceAndCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix host")
	}
	appDir := t.TempDir()
	name := "zerg-windows-amd64-session-1796068437497678100"
	work, err := New(appDir, "windows", "amd64", name)
	if err != nil {
		t.Fatal(err)
	}
	cleanWorkspace(t, work)
	if got := filepath.Base(filepath.Dir(work.Root)); got != name {
		t.Fatalf("cross-target Windows workspace name directory = %q, want %q", got, name)
	}
	output := filepath.Join(work.BinDir, name+".exe")
	if err := os.WriteFile(output, []byte("artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveOutputWorkspace(appDir, "windows", "amd64", name+"-other", output); err == nil {
		t.Fatal("accepted cleanup with the wrong logical name")
	}
	if _, err := os.Stat(work.Root); err != nil {
		t.Fatalf("rejected cleanup removed workspace: %v", err)
	}
	if err := RemoveOutputWorkspace(appDir, "windows", "amd64", name, output); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work.Root); !os.IsNotExist(err) {
		t.Fatalf("matching cross-target workspace was not removed: %v", err)
	}
}
