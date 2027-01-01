package assets

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
)

// setupGarble also runs when the server commit is unchanged: a local rebuild
// can embed a newer compiler tool without changing the server's version marker.
func setupGarble(appDir string) error {
	name := "garble"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	assetPath := path.Join("fs", runtime.GOOS, runtime.GOARCH, name)
	want, err := assetsFs.ReadFile(assetPath)
	if err != nil {
		return fmt.Errorf("read embedded compiler tool %s: %w", assetPath, err)
	}
	directory := filepath.Join(appDir, GoDirName, "bin")
	destination := filepath.Join(directory, name)
	got, err := os.ReadFile(destination)
	if err == nil && bytes.Equal(got, want) {
		return os.Chmod(destination, 0700)
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read installed compiler tool %s: %w", destination, err)
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return fmt.Errorf("create compiler tool directory: %w", err)
	}
	file, err := os.CreateTemp(directory, ".garble-*")
	if err != nil {
		return fmt.Errorf("stage compiler tool: %w", err)
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	if err := file.Chmod(0700); err != nil {
		return fmt.Errorf("set compiler tool permissions: %w", err)
	}
	if _, err := file.Write(want); err != nil {
		return fmt.Errorf("write compiler tool: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close compiler tool: %w", err)
	}
	if err := os.Rename(file.Name(), destination); err != nil {
		return fmt.Errorf("install compiler tool %s: %w", destination, err)
	}
	return nil
}
