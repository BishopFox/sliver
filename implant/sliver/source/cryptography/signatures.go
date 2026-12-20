package cryptography

import (
	"bytes"
	"encoding/base64"
	"sync"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
)

var envelopeSecretsMu sync.Mutex
var envelopePrivateKey *signatures.PrivateKey
var envelopeVerificationKey *signatures.PublicKey

// {{if .Config.Debug}}

// SetEnvelopeSecrets replaces the embedded envelope identity in debug tests.
func SetEnvelopeSecrets(edSeed, pqSeed, serverPublic string) {
	envelopeSecretsMu.Lock()
	defer envelopeSecretsMu.Unlock()
	envelopeSigningSeed = edSeed
	envelopePQSigningSeed = pqSeed
	envelopeServerPublicKey = serverPublic
	envelopePrivateKey = nil
	envelopeVerificationKey = nil
}

// {{end}}

// GetEnvelopeSigningKey returns this build's independent signature keys.
func GetEnvelopeSigningKey() (*signatures.PrivateKey, error) {
	envelopeSecretsMu.Lock()
	defer envelopeSecretsMu.Unlock()
	if envelopePrivateKey != nil {
		return envelopePrivateKey, nil
	}
	edSeed, err := base64.RawStdEncoding.Strict().DecodeString(envelopeSigningSeed)
	if err != nil {
		return nil, signatures.ErrInvalidKey
	}
	defer clear(edSeed)
	pqSeed, err := base64.RawStdEncoding.Strict().DecodeString(envelopePQSigningSeed)
	if err != nil {
		return nil, signatures.ErrInvalidKey
	}
	defer clear(pqSeed)
	key, err := signatures.NewPrivateKey(edSeed, pqSeed)
	if err != nil {
		return nil, err
	}
	envelopePrivateKey = key
	return key, nil
}

func getEnvelopeServerPublicKey() (*signatures.PublicKey, error) {
	envelopeSecretsMu.Lock()
	defer envelopeSecretsMu.Unlock()
	if envelopeVerificationKey != nil {
		return envelopeVerificationKey, nil
	}
	encoded, err := base64.RawStdEncoding.Strict().DecodeString(envelopeServerPublicKey)
	if err != nil {
		return nil, signatures.ErrInvalidKey
	}
	key, err := signatures.ParsePublicKey(encoded)
	if err != nil {
		return nil, err
	}
	envelopeVerificationKey = key
	return key, nil
}

// SignEnvelope signs exact serialized protobuf bytes for an implant sender.
func SignEnvelope(data []byte) ([]byte, error) {
	key, err := GetEnvelopeSigningKey()
	if err != nil {
		return nil, err
	}
	return key.Sign(signatures.RoleImplant, signatures.PurposeEnvelope, data)
}

// VerifyServerEnvelope verifies both server signatures before protobuf decoding.
func VerifyServerEnvelope(prefix, data []byte) error {
	key, err := getEnvelopeServerPublicKey()
	if err != nil {
		return err
	}
	return signatures.VerifyParts(prefix, data, signatures.RoleServer, signatures.PurposeEnvelope, key)
}

func verifyServerFrame(frame []byte, purpose byte) ([]byte, error) {
	key, err := getEnvelopeServerPublicKey()
	if err != nil {
		return nil, err
	}
	return signatures.Verify(frame, signatures.RoleServer, purpose, key)
}

// VerifyPeerKey verifies a server-issued certificate for the exact peer KEM key.
func VerifyPeerKey(message []byte, certificate string) bool {
	frame, err := base64.RawStdEncoding.Strict().DecodeString(certificate)
	if err != nil {
		return false
	}
	payload, err := verifyServerFrame(frame, signatures.PurposePeerKey)
	return err == nil && bytes.Equal(message, payload)
}
