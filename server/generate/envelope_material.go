package generate

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/protobuf/clientpb"
)

// validateEnvelopeSigningMaterial checks the prepared identity without reading
// the worker's server keys or provisioning replacement build material.
func validateEnvelopeSigningMaterial(build *clientpb.ImplantBuild) error {
	if build == nil {
		return errors.New("missing envelope signing material")
	}
	if build.EnvelopeSignatureSuite != signatures.SuiteEd25519MLDSA65 {
		return errors.New("unsupported envelope signature suite")
	}
	edSeed, err := base64.RawStdEncoding.Strict().DecodeString(build.EnvelopeSigningSeed)
	if err != nil || len(edSeed) != signatures.SeedSize {
		return errors.New("invalid Ed25519 signing seed")
	}
	defer clear(edSeed)
	pqSeed, err := base64.RawStdEncoding.Strict().DecodeString(build.EnvelopePQSigningSeed)
	if err != nil || len(pqSeed) != signatures.SeedSize {
		return errors.New("invalid ML-DSA-65 signing seed")
	}
	defer clear(pqSeed)
	private, err := signatures.NewPrivateKey(edSeed, pqSeed)
	if err != nil {
		return err
	}
	public, err := base64.RawStdEncoding.Strict().DecodeString(build.EnvelopeSigningPublicKey)
	if err != nil || !bytes.Equal(public, private.PublicKey().Bytes()) {
		return errors.New("envelope signing public key does not match seeds")
	}
	id := private.PublicKey().ID()
	if build.EnvelopeSigningKeyID != hex.EncodeToString(id[:]) {
		return errors.New("envelope signing key ID does not match public key")
	}
	return validateEnvelopePeerCertificate(build)
}

func validateEnvelopePeerCertificate(build *clientpb.ImplantBuild) error {
	serverPublic, err := base64.RawStdEncoding.Strict().DecodeString(build.EnvelopeServerPublicKey)
	if err != nil {
		return errors.New("invalid server envelope verification key")
	}
	server, err := signatures.ParsePublicKey(serverPublic)
	if err != nil {
		return errors.New("invalid server envelope verification key")
	}
	certificate, err := base64.RawStdEncoding.Strict().DecodeString(build.PeerPublicKeySignature)
	if err != nil || build.PeerPublicKey == "" {
		return errors.New("invalid peer key certificate")
	}
	peer, err := signatures.Verify(certificate, signatures.RoleServer, signatures.PurposePeerKey, server)
	if err != nil || !bytes.Equal(peer, []byte(build.PeerPublicKey)) {
		return errors.New("peer key certificate does not match server pin and peer key")
	}
	return nil
}
