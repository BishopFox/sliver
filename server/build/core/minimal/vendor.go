package minimal

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxVendorEntries = 20_000
	maxVendorBytes   = 256 << 20
)

//go:embed vendor.tar.gz
var vendorArchive []byte

// stageVendor expands the pinned Cargo dependencies into the private build
// workspace. The archive is embedded in the installed executor.
func stageVendor(sourceDir string) error {
	stream, err := gzip.NewReader(bytes.NewReader(vendorArchive))
	if err != nil {
		return fmt.Errorf("open embedded Cargo dependencies: %w", err)
	}
	defer func() { _ = stream.Close() }()

	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return fmt.Errorf("open Cargo dependency workspace: %w", err)
	}
	defer func() { _ = root.Close() }()

	archive := tar.NewReader(stream)
	entries := 0
	var expanded int64
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			_, err = io.Copy(io.Discard, stream)
			return err
		}
		if err != nil {
			return fmt.Errorf("read embedded Cargo dependencies: %w", err)
		}
		entries++
		if entries > maxVendorEntries {
			return errors.New("embedded Cargo dependency archive has too many entries")
		}
		local, err := vendorEntryPath(header.Name)
		if err != nil {
			return err
		}
		written, err := stageVendorEntry(root, archive, header, local, maxVendorBytes-expanded)
		if err != nil {
			return err
		}
		expanded += written
	}
}

func vendorEntryPath(name string) (string, error) {
	path := strings.TrimSuffix(name, "/")
	local, err := filepath.Localize(path)
	if err != nil || strings.Contains(path, "\\") ||
		path != "vendor" && !strings.HasPrefix(path, "vendor/") {
		return "", fmt.Errorf("unsafe embedded Cargo dependency path %q", name)
	}
	return local, nil
}

func stageVendorEntry(root *os.Root, archive io.Reader, header *tar.Header, name string, remaining int64) (int64, error) {
	switch header.Typeflag {
	case tar.TypeDir:
		if err := root.MkdirAll(name, 0700); err != nil {
			return 0, fmt.Errorf("create Cargo dependency directory: %w", err)
		}
		return 0, nil
	case tar.TypeReg: // tar.Reader normalizes legacy regular file headers.
		if header.Size < 0 || header.Size > remaining {
			return 0, errors.New("embedded Cargo dependencies exceed size limit")
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return 0, fmt.Errorf("create Cargo dependency parent: %w", err)
		}
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return 0, fmt.Errorf("create Cargo dependency file: %w", err)
		}
		_, copyErr := io.CopyN(file, archive, header.Size)
		return header.Size, errors.Join(copyErr, file.Close())
	default:
		return 0, fmt.Errorf("unsupported embedded Cargo dependency entry %q", header.Name)
	}
}
