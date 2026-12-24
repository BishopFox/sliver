package aitools

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBOFFileArgumentsConfinedToPackage(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "extension")
	cwd := filepath.Join(base, "cwd")
	want := []byte{'p', 'a', 'c', 'k', 'a', 'g', 'e', 0, 0xff}
	for name, data := range map[string][]byte{
		"extension/data/input.bin": want,
		"outside.bin":              []byte("outside package"),
		"sibling/input.bin":        []byte("sibling package"),
		"cwd/data/input.bin":       []byte("wrong working directory"),
	} {
		path := filepath.Join(base, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(cwd)

	symlinks := true
	for name, target := range map[string]string{
		"safe-link.bin":  "data/input.bin",
		"file-link.bin":  "../outside.bin",
		"directory-link": "../sibling",
	} {
		if err := os.Symlink(filepath.FromSlash(target), filepath.Join(root, name)); err != nil {
			if runtime.GOOS != "windows" {
				t.Fatalf("create symlink: %v", err)
			}
			t.Logf("symlink cases unavailable: %v", err)
			symlinks = false
			break
		}
	}

	cases := []struct {
		name    string
		path    string
		allowed bool
		symlink bool
	}{
		{name: "package relative", path: "data/input.bin", allowed: true},
		{name: "outside absolute", path: filepath.Join(base, "outside.bin")},
		{name: "inside absolute", path: filepath.Join(root, "data", "input.bin")},
		{name: "parent traversal", path: "../outside.bin"},
		{name: "nested traversal", path: "data/../../outside.bin"},
		{name: "sibling package", path: "../sibling/input.bin"},
		{name: "missing file", path: "missing.bin"},
		{name: "nul path", path: "data/input.bin\x00"},
		{name: "safe symlink", path: "safe-link.bin", allowed: true, symlink: true},
		{name: "file symlink escape", path: "file-link.bin", symlink: true},
		{name: "directory symlink escape", path: "directory-link/input.bin", symlink: true},
	}
	for _, route := range []string{"native", "legacy"} {
		for _, source := range []string{"raw", "named", "default"} {
			for _, test := range cases {
				t.Run(route+"/"+source+"/"+test.name, func(t *testing.T) {
					if test.symlink && !symlinks {
						t.Skip("symlinks unavailable")
					}
					assertBOFFileArgument(t, root, route, source, test.path, test.allowed, want)
				})
			}
		}
	}
}

func assertBOFFileArgument(t *testing.T, root, route, source, path string, allowed bool, want []byte) {
	t.Helper()
	arg := &aiExtensionArgument{Name: "input", Type: "file"}
	command := &aiExtensionCommand{
		Entrypoint: "go",
		Arguments:  []*aiExtensionArgument{arg},
		Manifest:   &aiExtensionManifest{RootPath: root},
	}
	args := []string{"--input", path}
	switch source {
	case "named":
		var err error
		args, err = resolveExtensionArgumentTokens(command, nil, map[string]any{"input": path})
		if err != nil {
			t.Fatal(err)
		}
	case "default":
		arg.Optional, arg.Default = true, path
		args = nil
	}
	var packed []byte
	var err error
	if route == "native" {
		packed, err = parseBOFArguments(command, args)
	} else {
		packed, err = buildBOFExtensionArgs(command, []byte("fixture-bof"), args)
	}
	if !allowed {
		if err == nil || packed != nil {
			t.Fatalf("unsafe or invalid file accepted: packed=%x err=%v", packed, err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	assertBOFFileTestData(t, packed, route == "legacy", want)
}

func TestBOFFileArgumentsRequirePackageRoot(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "input.bin"), []byte("cwd canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)

	for name, manifest := range map[string]*aiExtensionManifest{
		"missing manifest": nil,
		"empty root":       {},
		"nonexistent root": {RootPath: filepath.Join(t.TempDir(), "missing")},
	} {
		for _, source := range []string{"explicit", "default"} {
			t.Run(name+"/"+source, func(t *testing.T) {
				arg := &aiExtensionArgument{Name: "input", Type: "file"}
				args := []string{"--input", "input.bin"}
				if source == "default" {
					arg.Optional, arg.Default = true, "input.bin"
					args = nil
				}
				command := &aiExtensionCommand{Arguments: []*aiExtensionArgument{arg}, Manifest: manifest}
				if packed, err := parseBOFArguments(command, args); err == nil || packed != nil {
					t.Fatalf("file accepted without usable package root: packed=%x err=%v", packed, err)
				}
			})
		}
	}
}

func TestBOFArgumentsWithoutFileReadsNeedNoPackageRoot(t *testing.T) {
	for _, emptyDefault := range []any{nil, ""} {
		command := &aiExtensionCommand{Arguments: []*aiExtensionArgument{{
			Name: "input", Type: "file", Optional: true, Default: emptyDefault,
		}}}
		packed, err := parseBOFArguments(command, nil)
		if err != nil {
			t.Fatalf("empty default %v: %v", emptyDefault, err)
		}
		assertBOFFileTestData(t, packed, false, nil)
	}
	command := &aiExtensionCommand{Arguments: []*aiExtensionArgument{
		{Name: "name", Type: "string"},
		{Name: "count", Type: "int", Optional: true, Default: 7},
	}}
	packed, err := parseBOFArguments(command, []string{"--name", "ok"})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{11, 0, 0, 0, 3, 0, 0, 0, 'o', 'k', 0, 7, 0, 0, 0}
	if !bytes.Equal(packed, want) {
		t.Fatalf("scalar arguments changed: got %x, want %x", packed, want)
	}
}

func assertBOFFileTestData(t *testing.T, packed []byte, legacy bool, want []byte) {
	t.Helper()
	reader := bytes.NewReader(packed)
	body := readBOFTestField(t, reader)
	if reader.Len() != 0 {
		t.Fatal("unexpected bytes after BOF buffer")
	}
	if legacy {
		reader = bytes.NewReader(body)
		if got := readBOFTestField(t, reader); !bytes.Equal(got, []byte("go\x00")) {
			t.Fatalf("unexpected entrypoint: %q", got)
		}
		if got := readBOFTestField(t, reader); !bytes.Equal(got, []byte("fixture-bof")) {
			t.Fatalf("unexpected BOF data: %q", got)
		}
		arguments := readBOFTestField(t, reader)
		if reader.Len() != 0 {
			t.Fatal("unexpected legacy wrapper fields")
		}
		reader = bytes.NewReader(arguments)
		body = readBOFTestField(t, reader)
		if reader.Len() != 0 {
			t.Fatal("unexpected bytes after nested BOF buffer")
		}
	}
	reader = bytes.NewReader(body)
	if got := readBOFTestField(t, reader); !bytes.Equal(got, want) {
		t.Fatalf("unexpected file data: got %x, want %x", got, want)
	}
	if reader.Len() != 0 {
		t.Fatal("unexpected fields after file argument")
	}
}

func readBOFTestField(t *testing.T, reader *bytes.Reader) []byte {
	t.Helper()
	var size uint32
	if err := binary.Read(reader, binary.LittleEndian, &size); err != nil {
		t.Fatal(err)
	}
	if uint64(size) > uint64(reader.Len()) {
		t.Fatalf("field size %d exceeds remaining buffer %d", size, reader.Len())
	}
	data := make([]byte, int(size))
	if _, err := io.ReadFull(reader, data); err != nil {
		t.Fatal(err)
	}
	return data
}
