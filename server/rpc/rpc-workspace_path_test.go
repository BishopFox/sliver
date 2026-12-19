package rpc

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"runtime"

	"github.com/bishopfox/sliver/server/generate"
)

func testBuildWorkspaceParent(targetOS, targetArch, name string) string {
	nameDir := name
	if runtime.GOOS == "windows" && targetOS == "windows" {
		sum := sha256.Sum256([]byte(name))
		nameDir = hex.EncodeToString(sum[:16])
	}
	return filepath.Join(generate.GetSliversDir(), targetOS, targetArch, nameDir)
}
