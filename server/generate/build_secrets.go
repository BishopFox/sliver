package generate

import (
	"crypto/rand"
	"encoding/base64"
)

// RandomBuildSecret returns an independent 256-bit secret for a single build.
func RandomBuildSecret() (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(secret[:]), nil
}
