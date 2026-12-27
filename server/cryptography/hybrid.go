package cryptography

// Hybrid key exchange primitives for implant/server and pivot sessions.

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/bishopfox/sliver/server/db"
)

const (
	hybridServerKeyPairKey  = "server.hybrid-kem"
	keyExchangeVersion      = byte(1)
	hybridEncapsulationSize = 1120
	keyExchangeWireSize     = sha256.Size + 1 + hybridEncapsulationSize + sha256.Size + 16 + sha256.Size
	keyExchangeHPKEInfo     = "sliver-key-exchange-v1"
	keyExchangeMACInfo      = "sliver-key-exchange-v1/mac"
	keyExchangeSessionInfo  = "sliver-key-exchange-v1/session/"
)

// HybridKeyPair holds a serialized ML-KEM-768/X25519 HPKE key pair.
type HybridKeyPair struct {
	Public  string `json:"public"`
	Private string `json:"private"`
}

// RandomHybridKeyPair creates a new hybrid KEM recipient.
func RandomHybridKeyPair() (*HybridKeyPair, error) {
	privateKey, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		return nil, err
	}
	privateBytes, err := privateKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &HybridKeyPair{
		Public:  base64.RawStdEncoding.EncodeToString(privateKey.PublicKey().Bytes()),
		Private: base64.RawStdEncoding.EncodeToString(privateBytes),
	}, nil
}

// HybridEncrypt seals a message to a hybrid public key for the given protocol context.
func HybridEncrypt(recipientPublicKey string, plaintext []byte, info string) ([]byte, error) {
	publicBytes, err := base64.RawStdEncoding.Strict().DecodeString(recipientPublicKey)
	if err != nil {
		return nil, err
	}
	publicKey, err := hpke.MLKEM768X25519().NewPublicKey(publicBytes)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(publicKey, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(info), plaintext)
}

// HybridDecrypt opens a hybrid HPKE message for the given protocol context.
func HybridDecrypt(recipientPrivateKey string, ciphertext []byte, info string) ([]byte, error) {
	privateBytes, err := base64.RawStdEncoding.Strict().DecodeString(recipientPrivateKey)
	if err != nil {
		return nil, err
	}
	privateKey, err := hpke.MLKEM768X25519().NewPrivateKey(privateBytes)
	if err != nil {
		return nil, err
	}
	return hpke.Open(privateKey, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(info), ciphertext)
}

// OpenKeyExchange verifies and opens a versioned implant key exchange.
// The per-build MAC is verified before the public-key operation or replay write.
func OpenKeyExchange(serverPrivateKey, authSecret string, wire []byte) ([sha256.Size]byte, error) {
	var sessionKey [sha256.Size]byte
	if len(wire) != keyExchangeWireSize || wire[sha256.Size] != keyExchangeVersion {
		return sessionKey, ErrDecryptFailed
	}
	secret, err := base64.RawStdEncoding.Strict().DecodeString(authSecret)
	if err != nil || len(secret) != sha256.Size {
		return sessionKey, ErrDecryptFailed
	}
	defer clear(secret)
	message := wire[:len(wire)-sha256.Size]
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(keyExchangeMACInfo))
	mac.Write(message)
	if !hmac.Equal(mac.Sum(nil), wire[len(wire)-sha256.Size:]) {
		return sessionKey, ErrDecryptFailed
	}
	seed, err := HybridDecrypt(serverPrivateKey, wire[sha256.Size+1:len(wire)-sha256.Size], keyExchangeHPKEInfo)
	if err != nil || len(seed) != sha256.Size {
		return sessionKey, ErrDecryptFailed
	}
	defer clear(seed)
	transcriptHash := sha256.Sum256(wire)
	derived, err := hkdf.Key(sha256.New, seed, secret, keyExchangeSessionInfo+string(transcriptHash[:]), sha256.Size)
	if err != nil {
		return sessionKey, err
	}
	copy(sessionKey[:], derived)
	clear(derived)
	if err := db.CheckKeyExReplay(wire); err != nil {
		return [sha256.Size]byte{}, ErrReplayAttack
	}
	return sessionKey, nil
}

// HybridServerKeyPair loads or creates the server's persistent hybrid recipient key.
func HybridServerKeyPair() *HybridKeyPair {
	data, err := db.GetKeyValue(hybridServerKeyPairKey)
	if errors.Is(err, db.ErrRecordNotFound) {
		keyPair, err := RandomHybridKeyPair()
		if err != nil {
			panic(err)
		}
		encoded, err := json.Marshal(keyPair)
		if err != nil {
			panic(err)
		}
		data, err = db.LoadOrStoreKeyValue(hybridServerKeyPairKey, string(encoded))
		if err != nil {
			panic(err)
		}
	} else if err != nil {
		panic(err)
	}
	keyPair := &HybridKeyPair{}
	if err := json.Unmarshal([]byte(data), keyPair); err != nil {
		panic(err)
	}
	return keyPair
}
