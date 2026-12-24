package aitools

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// normalizePackageArtifactPath preserves legacy package-root notation and
// Windows separators, but rejects traversal before cleaning can hide it.
// The result is a slash-separated, package-relative path on every host OS.
func normalizePackageArtifactPath(manifestPath string) (string, error) {
	normalized := strings.ReplaceAll(manifestPath, "\\", "/")
	if strings.HasPrefix(normalized, "//") || strings.ContainsAny(normalized, ":\x00") {
		return "", fmt.Errorf("artifact path must be relative to the package")
	}
	for _, component := range strings.Split(normalized, "/") {
		if component == ".." {
			return "", fmt.Errorf("artifact path must not contain parent traversal")
		}
	}
	normalized = path.Clean(strings.TrimPrefix(normalized, "/"))
	if normalized == "." {
		return "", fmt.Errorf("missing artifact file path")
	}
	if _, err := filepath.Localize(normalized); err != nil {
		return "", fmt.Errorf("invalid package artifact path: %w", err)
	}
	return normalized, nil
}

// openPackageRoot anchors the package directory at its trusted parent store.
// Root paths are derived by discovery, never from manifest or tool arguments.
// Opening the child through the store also rejects package-directory symlinks
// that escape the store, including replacements after directory enumeration.
func openPackageRoot(rootPath string) (*os.Root, error) {
	if rootPath == "" {
		return nil, fmt.Errorf("missing package root")
	}
	rootPath = filepath.Clean(rootPath)
	store, err := os.OpenRoot(filepath.Dir(rootPath))
	if err != nil {
		return nil, err
	}
	defer func() { _ = store.Close() }()
	return store.OpenRoot(filepath.Base(rootPath))
}

// readPackageFile accepts only slash-separated relative paths. The read itself
// is rooted; a prior successful stat is never used as authorization to read an
// ordinary host path, since symlinks can change between those operations.
func readPackageFile(rootPath, relativePath string) ([]byte, error) {
	localPath, err := filepath.Localize(relativePath)
	if err != nil {
		return nil, fmt.Errorf("file path must be slash-separated and relative to the package: %w", err)
	}
	root, err := openPackageRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open package root: %w", err)
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(localPath)
}

func statPackageFile(rootPath, relativePath string) (os.FileInfo, error) {
	localPath, err := filepath.Localize(relativePath)
	if err != nil {
		return nil, fmt.Errorf("file path must be slash-separated and relative to the package: %w", err)
	}
	root, err := openPackageRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open package root: %w", err)
	}
	defer func() { _ = root.Close() }()
	return root.Stat(localPath)
}
