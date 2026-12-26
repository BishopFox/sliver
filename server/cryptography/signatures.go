package cryptography

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/server/db"
)

const envelopeServerKeyName = "server.envelope-signing-v2"

var envelopeServerKeyMu sync.Mutex
var envelopeServerKey *signatures.PrivateKey

type envelopeSigningKey struct {
	Version     int    `json:"version"`
	Suite       int    `json:"suite"`
	Ed25519Seed []byte `json:"ed25519_seed"`
	MLDSA65Seed []byte `json:"mldsa65_seed"`
}

// EnvelopeServerPrivateKey loads or atomically provisions the server's dedicated
// envelope identity. Signing seeds are independent of each other and of KEM keys.
func EnvelopeServerPrivateKey() (*signatures.PrivateKey, error) {
	envelopeServerKeyMu.Lock()
	defer envelopeServerKeyMu.Unlock()
	if envelopeServerKey != nil {
		return envelopeServerKey, nil
	}
	encoded, err := db.GetKeyValue(envelopeServerKeyName)
	if errors.Is(err, db.ErrRecordNotFound) {
		candidate := envelopeSigningKey{
			Version: signatures.Version, Suite: signatures.SuiteEd25519MLDSA65,
			Ed25519Seed: make([]byte, signatures.SeedSize),
			MLDSA65Seed: make([]byte, signatures.SeedSize),
		}
		defer clear(candidate.Ed25519Seed)
		defer clear(candidate.MLDSA65Seed)
		if _, err := rand.Read(candidate.Ed25519Seed); err != nil {
			return nil, err
		}
		if _, err := rand.Read(candidate.MLDSA65Seed); err != nil {
			return nil, err
		}
		data, err := json.Marshal(candidate)
		if err != nil {
			return nil, err
		}
		defer clear(data)
		encoded, err = db.LoadOrStoreKeyValue(envelopeServerKeyName, string(data))
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var stored envelopeSigningKey
	if err := json.Unmarshal([]byte(encoded), &stored); err != nil {
		return nil, errors.New("invalid server envelope signing identity")
	}
	defer clear(stored.Ed25519Seed)
	defer clear(stored.MLDSA65Seed)
	if stored.Version != signatures.Version || stored.Suite != signatures.SuiteEd25519MLDSA65 {
		return nil, errors.New("unsupported server envelope signing identity")
	}
	key, err := signatures.NewPrivateKey(stored.Ed25519Seed, stored.MLDSA65Seed)
	if err != nil {
		return nil, err
	}
	envelopeServerKey = key
	return key, nil
}

// EnvelopeServerPublicKey returns the unpadded base64 verification-key bundle.
func EnvelopeServerPublicKey() (string, error) {
	key, err := EnvelopeServerPrivateKey()
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// EnvelopeServerSign authenticates payload for the specified protocol purpose.
func EnvelopeServerSign(payload []byte, purpose byte) ([]byte, error) {
	key, err := EnvelopeServerPrivateKey()
	if err != nil {
		return nil, err
	}
	return key.Sign(signatures.RoleServer, purpose, payload)
}

// EnvelopeServerSignPeerKey binds a peer KEM key to the server identity.
func EnvelopeServerSignPeerKey(public []byte) (string, error) {
	frame, err := EnvelopeServerSign(public, signatures.PurposePeerKey)
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(frame), nil
}
