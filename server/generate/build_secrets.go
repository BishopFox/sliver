package generate

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/protobuf/clientpb"
)

// RandomBuildSecret returns an independent 256-bit secret for a single build.
func RandomBuildSecret() (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(secret[:]), nil
}

// populateEnvelopeSigningMaterial provisions independent signing seeds and the
// public verification record once, before local or remote compilation.
func populateEnvelopeSigningMaterial(build *clientpb.ImplantBuild) error {
	var edSeed, pqSeed [32]byte
	if _, err := rand.Read(edSeed[:]); err != nil {
		return err
	}
	defer clear(edSeed[:])
	if _, err := rand.Read(pqSeed[:]); err != nil {
		return err
	}
	defer clear(pqSeed[:])
	key, err := signatures.NewPrivateKey(edSeed[:], pqSeed[:])
	if err != nil {
		return err
	}
	public := key.PublicKey()
	id := public.ID()
	build.EnvelopeSigningSeed = base64.RawStdEncoding.EncodeToString(edSeed[:])
	build.EnvelopePQSigningSeed = base64.RawStdEncoding.EncodeToString(pqSeed[:])
	build.EnvelopeSigningPublicKey = base64.RawStdEncoding.EncodeToString(public.Bytes())
	build.EnvelopeSigningKeyID = hex.EncodeToString(id[:])
	build.EnvelopeSignatureSuite = uint32(signatures.SuiteEd25519MLDSA65)
	return nil
}
