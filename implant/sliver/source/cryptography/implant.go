package cryptography

/*
	Sliver Implant Framework
	Copyright (C) 2021  Bishop Fox

	This program is free software: you can redistribute it and/or modify
	it under the terms of the GNU General Public License as published by
	the Free Software Foundation, either version 3 of the License, or
	(at your option) any later version.

	This program is distributed in the hope that it will be useful,
	but WITHOUT ANY WARRANTY; without even the implied warranty of
	MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
	GNU General Public License for more details.

	You should have received a copy of the GNU General Public License
	along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	// {{if .Config.Debug}}
	"log"
	// {{end}}
)

var (
	// PeerPublicKey is this implant's serialized hybrid KEM public key.
	PeerPublicKey = "{{.Build.PeerPublicKey}}"
	// peerPrivateKey is this implant's serialized hybrid KEM private key.
	peerPrivateKey = "{{.Build.PeerPrivateKey}}"
	// PeerPublicKeySignature is the server's signature over PeerPublicKey.
	PeerPublicKeySignature = `{{.Build.PeerPublicKeySignature}}`
	// serverPublicKey is the server's static hybrid KEM public key.
	serverPublicKey = "{{.Build.HybridServerPublicKey}}"
	// keyExchangeAuthSecret is independent of the hybrid and signing keys.
	keyExchangeAuthSecret = "{{.Build.KeyExchangeAuthSecret}}"
	// envelopeSigningSeed is an independent Ed25519 signing seed.
	envelopeSigningSeed = "{{.Build.EnvelopeSigningSeed}}"
	// envelopePQSigningSeed is an independent ML-DSA-65 signing seed.
	envelopePQSigningSeed = "{{.Build.EnvelopePQSigningSeed}}"
	// envelopeServerPublicKey pins both server envelope verification keys.
	envelopeServerPublicKey = "{{.Build.EnvelopeServerPublicKey}}"
	// serverMinisignPublicKey - The server's minisign public key
	serverMinisignPublicKey = `{{.Build.MinisignServerPublicKey}}`

	// ErrInvalidPeerKey - Peer to peer key exchange failed
	ErrInvalidPeerKey = errors.New("invalid peer key")
)

const (
	keyExchangeVersion       = byte(1)
	keyExchangeHPKEInfo      = "sliver-key-exchange-v1"
	keyExchangeAuthDomain    = "sliver-key-exchange-v1/mac"
	keyExchangeSessionInfo   = "sliver-key-exchange-v1/session/"
	pivotPeerKeyExchangeInfo = "sliver-peer-key-exchange-v1"
)

// {{if .Config.Debug}} - Used for unit tests, remove from normal builds where these values are set at compile-time

// SetSecrets replaces embedded secrets in debug builds for unit tests.
func SetSecrets(peerPublic, peerPrivate, peerPublicSig, serverPublic, authSecret, signingSeed, minisignServerPublicKey string) {
	envelopeSecretsMu.Lock()
	defer envelopeSecretsMu.Unlock()
	PeerPublicKey = peerPublic
	peerPrivateKey = peerPrivate
	PeerPublicKeySignature = peerPublicSig
	serverPublicKey = serverPublic
	keyExchangeAuthSecret = authSecret
	envelopeSigningSeed = signingSeed
	serverMinisignPublicKey = minisignServerPublicKey
	envelopePrivateKey = nil
	envelopeVerificationKey = nil
}

// {{end}}

// GetPeerHybridKeyPair returns the implant's hybrid pivot key pair.
func GetPeerHybridKeyPair() *HybridKeyPair {
	return &HybridKeyPair{
		Public:  PeerPublicKey,
		Private: peerPrivateKey,
	}
}

// GetEnvelopeSigningSeed returns the independent seed for envelope signatures.
func GetEnvelopeSigningSeed() ([32]byte, error) {
	var seed [32]byte
	decoded, err := base64.RawStdEncoding.DecodeString(envelopeSigningSeed)
	if err != nil || len(decoded) != len(seed) {
		return seed, errors.New("invalid envelope signing seed")
	}
	copy(seed[:], decoded)
	clear(decoded)
	return seed, nil
}

// MinisignVerify - Verify a minisign signature
func MinisignVerify(message []byte, signature string) bool {
	serverPublicKey, err := DecodeMinisignPublicKey(serverMinisignPublicKey)
	if err != nil {
		// {{if .Config.Debug}}
		log.Printf("failed to decode minisign public key: %s", err)
		// {{end}}
		return false
	}
	sig, err := DecodeMinisignSignature(signature)
	if err != nil {
		// {{if .Config.Debug}}
		log.Printf("failed to decode minisign signature: %s", err)
		// {{end}}
		return false
	}
	valid, err := serverPublicKey.Verify(message, sig)
	if err != nil {
		// {{if .Config.Debug}}
		log.Printf("minisign signature validation error: %s", err)
		// {{end}}
		return false
	}
	// {{if .Config.Debug}}
	log.Printf("minisign signature validation: %v", valid)
	// {{end}}
	return valid
}

// NewKeyExchange creates a single-use hybrid HPKE initialization message and
// derives the session traffic key from its random seed and independent build
// authentication secret. The first 32 bytes identify the implant build.
func NewKeyExchange() ([]byte, [32]byte, error) {
	var sessionKey [32]byte
	authSecret, err := base64.RawStdEncoding.DecodeString(keyExchangeAuthSecret)
	if err != nil || len(authSecret) != 32 {
		return nil, sessionKey, errors.New("invalid key exchange authentication secret")
	}
	defer clear(authSecret)

	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, sessionKey, err
	}
	defer clear(seed[:])
	ciphertext, err := HybridEncrypt(serverPublicKey, seed[:], keyExchangeHPKEInfo)
	if err != nil {
		return nil, sessionKey, err
	}

	publicDigest := sha256.Sum256([]byte(PeerPublicKey))
	wire := make([]byte, 0, len(publicDigest)+1+len(ciphertext)+sha256.Size)
	wire = append(wire, publicDigest[:]...)
	wire = append(wire, keyExchangeVersion)
	wire = append(wire, ciphertext...)
	mac := hmac.New(sha256.New, authSecret)
	_, _ = mac.Write([]byte(keyExchangeAuthDomain))
	_, _ = mac.Write(wire)
	wire = append(wire, mac.Sum(nil)...)

	transcriptHash := sha256.Sum256(wire)
	info := make([]byte, 0, len(keyExchangeSessionInfo)+len(transcriptHash))
	info = append(info, keyExchangeSessionInfo...)
	info = append(info, transcriptHash[:]...)
	derived, err := hkdf.Key(sha256.New, seed[:], authSecret, string(info), len(sessionKey))
	if err != nil {
		return nil, sessionKey, err
	}
	copy(sessionKey[:], derived)
	clear(derived)
	return wire, sessionKey, nil
}

// HybridEncryptToPeer verifies the recipient's server-signed hybrid public key.
func HybridEncryptToPeer(recipientPublicKey []byte, recipientPublicKeySig string, plaintext []byte) ([]byte, error) {
	valid := VerifyPeerKey(recipientPublicKey, recipientPublicKeySig)
	if !valid {
		return nil, ErrInvalidPeerKey
	}
	ciphertext, err := HybridEncrypt(string(recipientPublicKey), plaintext, pivotPeerKeyExchangeInfo)
	if err != nil {
		return nil, err
	}
	return ciphertext, nil
}

// HybridDecryptFromPeer verifies the claimed peer key and decrypts the key seed.
func HybridDecryptFromPeer(senderPublicKey []byte, senderPublicKeySig string, ciphertext []byte) ([]byte, error) {
	valid := VerifyPeerKey(senderPublicKey, senderPublicKeySig)
	if !valid {
		return nil, ErrInvalidPeerKey
	}
	keyPair := GetPeerHybridKeyPair()
	plaintext, err := HybridDecrypt(keyPair.Private, ciphertext, pivotPeerKeyExchangeInfo)
	if err != nil {
		return nil, err
	}
	return plaintext, nil
}
