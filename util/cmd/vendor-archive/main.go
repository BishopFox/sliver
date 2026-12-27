// Command vendor-archive prepares the locked Rust dependencies embedded by the
// server. Cargo validates downloaded packages against Cargo.lock.
package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	archiveRelativePath = "server/build/core/minimal/vendor.tar.gz"
	patchRelativePath   = "implant/zerg/source/patches/purecrypto-0.10.6-sliver-mtls.patch"
	patchedPackage      = "purecrypto-0.10.6"
)

var inputs = []string{
	"implant/zerg/source/Cargo.toml",
	"implant/zerg/source/Cargo.lock",
	"implant/zerg/source/.cargo/config.toml",
	patchRelativePath,
	"util/cmd/vendor-archive/main.go",
}

// These are executable in the pinned crate archives. Record the modes here so
// the generated tar is identical on hosts with different file mode semantics.
var executableVendorFiles = map[string]bool{
	"vendor/compcol-0.8.0/tools/embed-crosscheck.sh":     true,
	"vendor/redox_syscall-0.5.18/src/scheme/generate.sh": true,
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() (runErr error) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}
	inputDigest, err := digestInputs(repoRoot)
	if err != nil {
		return err
	}
	archivePath := filepath.Join(repoRoot, filepath.FromSlash(archiveRelativePath))
	if currentArchive(archivePath, inputDigest) {
		return nil
	}

	workDir, err := os.MkdirTemp("", "sliver-vendor-archive-")
	if err != nil {
		return fmt.Errorf("create vendor archive workspace: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(workDir); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("remove vendor archive workspace: %w", err))
		}
	}()

	vendorDir := filepath.Join(workDir, "vendor")
	manifestPath := filepath.Join(repoRoot, "implant", "zerg", "source", "Cargo.toml")
	command := exec.Command("cargo", "vendor", "--locked", "--versioned-dirs",
		"--manifest-path", manifestPath, vendorDir)
	command.Dir = repoRoot
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("vendor locked Cargo dependencies: %w\n%s", err, output)
	}

	patchPath := filepath.Join(repoRoot, filepath.FromSlash(patchRelativePath))
	command = exec.Command("git", "apply", "--directory=vendor/"+patchedPackage, patchPath)
	command.Dir = workDir
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("apply pinned Cargo dependency patch: %w\n%s", err, output)
	}
	if err := refreshPackageChecksums(filepath.Join(vendorDir, patchedPackage)); err != nil {
		return err
	}

	archiveDigest, err := writeArchive(archivePath, vendorDir)
	if err != nil {
		return err
	}
	markerPath := archivePath + ".inputs"
	if err := writeMarker(markerPath, inputDigest, archiveDigest); err != nil {
		return err
	}
	fmt.Printf("Prepared %s from locked Cargo dependencies\n", archiveRelativePath)
	return nil
}

func findRepoRoot() (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get current directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory, nil
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", errors.New("cannot find repository root")
		}
		directory = parent
	}
}

func digestInputs(repoRoot string) (string, error) {
	hash := sha256.New()
	for _, name := range inputs {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(name)))
		if err != nil {
			return "", fmt.Errorf("read vendor archive input %s: %w", name, err)
		}
		_, _ = io.WriteString(hash, name)
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(data)
		_, _ = hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func currentArchive(archivePath, inputDigest string) bool {
	marker, err := os.ReadFile(archivePath + ".inputs")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(marker))
	if len(fields) != 2 || fields[0] != inputDigest {
		return false
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return false
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if errors.Join(copyErr, closeErr) != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == fields[1]
}

func refreshPackageChecksums(packageDir string) (resultErr error) {
	manifestPath := filepath.Join(packageDir, ".cargo-checksum.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read Cargo package checksums: %w", err)
	}
	var checksum struct {
		Comment string            `json:"$comment"`
		Files   map[string]string `json:"files"`
		Package string            `json:"package"`
	}
	if err := json.Unmarshal(data, &checksum); err != nil {
		return fmt.Errorf("parse Cargo package checksums: %w", err)
	}
	root, err := os.OpenRoot(packageDir)
	if err != nil {
		return fmt.Errorf("open patched Cargo package: %w", err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close patched Cargo package: %w", err))
		}
	}()
	for name := range checksum.Files {
		local, err := filepath.Localize(name)
		if err != nil {
			return fmt.Errorf("invalid Cargo package path %q: %w", name, err)
		}
		file, err := root.Open(local)
		if err != nil {
			return fmt.Errorf("open patched Cargo file %q: %w", name, err)
		}
		hash := sha256.New()
		_, copyErr := io.Copy(hash, file)
		closeErr := file.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return fmt.Errorf("read patched Cargo file %q: %w", name, err)
		}
		checksum.Files[name] = hex.EncodeToString(hash.Sum(nil))
	}
	data, err = json.Marshal(checksum)
	if err != nil {
		return fmt.Errorf("encode patched Cargo checksums: %w", err)
	}
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		return fmt.Errorf("write patched Cargo checksums: %w", err)
	}
	return nil
}

func vendorPaths(vendorDir string) ([]string, error) {
	paths := make([]string, 0, 6000)
	if err := filepath.WalkDir(vendorDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("unsupported Cargo vendor path %q", path)
		}
		paths = append(paths, path)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("enumerate Cargo vendor files: %w", err)
	}
	slices.SortFunc(paths, func(a, b string) int {
		return strings.Compare(filepath.ToSlash(a), filepath.ToSlash(b))
	})
	return paths, nil
}

func writeArchive(archivePath, vendorDir string) (_ string, resultErr error) {
	paths, err := vendorPaths(vendorDir)
	if err != nil {
		return "", err
	}

	output, err := os.CreateTemp(filepath.Dir(archivePath), ".vendor-archive-*.tar.gz")
	if err != nil {
		return "", fmt.Errorf("create temporary Cargo archive: %w", err)
	}
	defer func() {
		resultErr = errors.Join(resultErr, cleanupTempFile(output))
	}()
	archiveHash := sha256.New()
	compressed := gzip.NewWriter(io.MultiWriter(output, archiveHash))
	compressed.ModTime = time.Unix(0, 0)
	compressed.OS = 255
	archive := tar.NewWriter(compressed)
	for _, path := range paths {
		if err := writeArchiveEntry(archive, filepath.Dir(vendorDir), path); err != nil {
			return "", err
		}
	}
	if err := errors.Join(archive.Close(), compressed.Close(), output.Close()); err != nil {
		return "", fmt.Errorf("close Cargo archive: %w", err)
	}
	if err := os.Chmod(output.Name(), 0o644); err != nil {
		return "", fmt.Errorf("set Cargo archive permissions: %w", err)
	}
	if err := os.Rename(output.Name(), archivePath); err != nil {
		return "", fmt.Errorf("install Cargo archive: %w", err)
	}
	return hex.EncodeToString(archiveHash.Sum(nil)), nil
}

func writeArchiveEntry(archive *tar.Writer, parent, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat Cargo vendor path: %w", err)
	}
	local, err := filepath.Rel(parent, path)
	if err != nil {
		return err
	}
	name := filepath.ToSlash(local)
	header := &tar.Header{Name: name, ModTime: time.Unix(0, 0)}
	if info.IsDir() {
		header.Typeflag = tar.TypeDir
		header.Mode = 0o755
	} else {
		header.Typeflag = tar.TypeReg
		header.Mode = 0o644
		if executableVendorFiles[name] {
			header.Mode = 0o755
		} else if info.Mode()&0o111 != 0 {
			return fmt.Errorf("unrecognized executable Cargo vendor file %s", name)
		}
		header.Size = info.Size()
	}
	if err := archive.WriteHeader(header); err != nil {
		return fmt.Errorf("write Cargo archive header %s: %w", local, err)
	}
	if info.IsDir() {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open Cargo vendor file %s: %w", local, err)
	}
	_, copyErr := io.Copy(archive, file)
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return fmt.Errorf("archive Cargo vendor file %s: %w", local, err)
	}
	return nil
}

func writeMarker(path, inputDigest, archiveDigest string) (resultErr error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".vendor-archive-inputs-*")
	if err != nil {
		return fmt.Errorf("create Cargo archive marker: %w", err)
	}
	defer func() {
		resultErr = errors.Join(resultErr, cleanupTempFile(file))
	}()
	if _, err := fmt.Fprintf(file, "%s %s\n", inputDigest, archiveDigest); err != nil {
		return fmt.Errorf("write Cargo archive marker: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close Cargo archive marker: %w", err)
	}
	if err := os.Chmod(file.Name(), 0o644); err != nil {
		return fmt.Errorf("set Cargo archive marker permissions: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("install Cargo archive marker: %w", err)
	}
	return nil
}

func cleanupTempFile(file *os.File) error {
	closeErr := file.Close()
	if errors.Is(closeErr, fs.ErrClosed) {
		closeErr = nil
	}
	removeErr := os.Remove(file.Name())
	if errors.Is(removeErr, fs.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}
