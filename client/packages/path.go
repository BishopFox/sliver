package packages

import (
	"fmt"
	"path/filepath"
)

// PackageDir preserves package basename handling while rejecting the store root
// and its parents as installation or removal destinations.
func PackageDir(root, name string) (string, error) {
	dir := filepath.Join(root, filepath.Base(name))
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("invalid package directory for %q", name)
	}
	return dir, nil
}
