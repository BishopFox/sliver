// Package signatures implements Sliver's versioned Ed25519 and ML-DSA-65
// signature frames. Both signatures are required to authenticate a frame.
package signatures

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
)

// Wire constants identify the supported signature suite and frame fields.
const (
	Version                  = 2
	SuiteEd25519MLDSA65      = 1
	RoleServer          byte = 1
	RoleImplant         byte = 2
	PurposeEnvelope     byte = 1
	PurposeCiphertext   byte = 2
	PurposeBootstrap    byte = 3
	PurposePeerKey      byte = 4
	SeedSize                 = 32
	PublicKeySize            = ed25519.PublicKeySize + mldsa.MLDSA65PublicKeySize
	HeaderSize               = 44
	SignatureSize            = ed25519.SignatureSize + mldsa.MLDSA65SignatureSize
	PrefixSize               = HeaderSize + SignatureSize
	messageDomain            = "sliver-signature-v2\x00"
	keyDomain                = "sliver-signature-key-v2\x00"
	context                  = "sliver-signature-v2"
)

var (
	// ErrInvalidKey reports missing or malformed signature key material.
	ErrInvalidKey = errors.New("invalid hybrid signature key")
	// ErrInvalidFrame reports an unsupported or malformed signature frame.
	ErrInvalidFrame = errors.New("invalid hybrid signature frame")
	// ErrInvalidSignature reports a frame that could not be authenticated.
	ErrInvalidSignature = errors.New("invalid hybrid signature")
)

// Header contains the authenticated identity and payload length of a frame.
type Header struct {
	KeyID         [32]byte
	PayloadLength uint32
}

// PublicKey holds both independently provisioned verification keys.
type PublicKey struct {
	ed ed25519.PublicKey
	pq *mldsa.PublicKey
	id [32]byte
}

// PrivateKey holds both independently provisioned signing keys.
type PrivateKey struct {
	ed     ed25519.PrivateKey
	pq     *mldsa.PrivateKey
	public *PublicKey
}

// NewPrivateKey reconstructs the signing keys from independent 32-byte seeds.
func NewPrivateKey(edSeed, pqSeed []byte) (*PrivateKey, error) {
	if len(edSeed) != SeedSize || len(pqSeed) != SeedSize {
		return nil, ErrInvalidKey
	}
	pq, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), pqSeed)
	if err != nil {
		return nil, err
	}
	ed := ed25519.NewKeyFromSeed(edSeed)
	encoded := make([]byte, 0, PublicKeySize)
	encoded = append(encoded, ed.Public().(ed25519.PublicKey)...)
	encoded = append(encoded, pq.PublicKey().Bytes()...)
	public, err := ParsePublicKey(encoded)
	if err != nil {
		return nil, err
	}
	return &PrivateKey{ed: ed, pq: pq, public: public}, nil
}

// ParsePublicKey decodes Ed25519 public bytes followed by ML-DSA-65 public bytes.
func ParsePublicKey(encoded []byte) (*PublicKey, error) {
	if len(encoded) != PublicKeySize {
		return nil, ErrInvalidKey
	}
	pq, err := mldsa.NewPublicKey(mldsa.MLDSA65(), encoded[ed25519.PublicKeySize:])
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	digest.Write([]byte(keyDomain))
	digest.Write([]byte{SuiteEd25519MLDSA65})
	digest.Write(encoded)
	key := &PublicKey{ed: append(ed25519.PublicKey(nil), encoded[:ed25519.PublicKeySize]...), pq: pq}
	copy(key.id[:], digest.Sum(nil))
	return key, nil
}

// Bytes returns a new copy of the raw composite public key encoding.
func (key *PublicKey) Bytes() []byte {
	if key == nil || key.pq == nil || len(key.ed) != ed25519.PublicKeySize {
		return nil
	}
	encoded := make([]byte, 0, PublicKeySize)
	encoded = append(encoded, key.ed...)
	return append(encoded, key.pq.Bytes()...)
}

// ID returns the suite-bound identifier of both public keys.
func (key *PublicKey) ID() [32]byte {
	if key == nil {
		return [32]byte{}
	}
	return key.id
}

// PublicKey returns the verification keys associated with this signer.
func (key *PrivateKey) PublicKey() *PublicKey {
	if key == nil {
		return nil
	}
	return key.public
}

func validRolePurpose(role, purpose byte) bool {
	return (role == RoleServer || role == RoleImplant) && purpose >= PurposeEnvelope && purpose <= PurposePeerKey
}

// ParseHeader checks the fixed wire header before payload allocation. The
// returned identity is untrusted until VerifyParts succeeds.
func ParseHeader(encoded []byte, role, purpose byte, maxPayloadLength uint32) (Header, error) {
	var header Header
	if len(encoded) != HeaderSize || !validRolePurpose(role, purpose) ||
		string(encoded[:4]) != "SLV2" || encoded[4] != Version ||
		encoded[5] != SuiteEd25519MLDSA65 || encoded[6] != role || encoded[7] != purpose {
		return header, ErrInvalidFrame
	}
	header.PayloadLength = binary.LittleEndian.Uint32(encoded[40:44])
	if header.PayloadLength > maxPayloadLength {
		return Header{}, ErrInvalidFrame
	}
	copy(header.KeyID[:], encoded[8:40])
	return header, nil
}

func signedMessage(header, payload []byte) []byte {
	message := make([]byte, 0, len(messageDomain)+HeaderSize+len(payload))
	message = append(message, messageDomain...)
	message = append(message, header...)
	return append(message, payload...)
}

// Sign signs the exact header and payload with both keys and returns a frame.
func (key *PrivateKey) Sign(role, purpose byte, payload []byte) ([]byte, error) {
	if key == nil || key.pq == nil || key.public == nil || len(key.ed) != ed25519.PrivateKeySize {
		return nil, ErrInvalidKey
	}
	if !validRolePurpose(role, purpose) || uint64(len(payload)) > math.MaxUint32 || len(payload) > math.MaxInt-PrefixSize {
		return nil, ErrInvalidFrame
	}
	frame := make([]byte, PrefixSize+len(payload))
	copy(frame[:4], "SLV2")
	frame[4], frame[5], frame[6], frame[7] = Version, SuiteEd25519MLDSA65, role, purpose
	copy(frame[8:40], key.public.id[:])
	binary.LittleEndian.PutUint32(frame[40:44], uint32(len(payload)))
	copy(frame[PrefixSize:], payload)
	message := signedMessage(frame[:HeaderSize], payload)
	copy(frame[HeaderSize:], ed25519.Sign(key.ed, message))
	pqSignature, err := key.pq.Sign(nil, message, &mldsa.Options{Context: context})
	if err != nil {
		return nil, err
	}
	copy(frame[HeaderSize+ed25519.SignatureSize:PrefixSize], pqSignature)
	return frame, nil
}

// VerifyParts authenticates a separately buffered prefix and payload. It checks
// both signatures before the caller may decode or act on the payload.
func VerifyParts(prefix, payload []byte, role, purpose byte, key *PublicKey) error {
	if key == nil || key.pq == nil || len(key.ed) != ed25519.PublicKeySize {
		return ErrInvalidKey
	}
	if len(prefix) != PrefixSize || uint64(len(payload)) > math.MaxUint32 || len(payload) > math.MaxInt-len(messageDomain)-HeaderSize {
		return ErrInvalidFrame
	}
	header, err := ParseHeader(prefix[:HeaderSize], role, purpose, uint32(len(payload)))
	if err != nil || uint64(header.PayloadLength) != uint64(len(payload)) {
		return ErrInvalidFrame
	}
	if header.KeyID != key.id {
		return ErrInvalidSignature
	}
	message := signedMessage(prefix[:HeaderSize], payload)
	if !ed25519.Verify(key.ed, message, prefix[HeaderSize:HeaderSize+ed25519.SignatureSize]) {
		return ErrInvalidSignature
	}
	if err := mldsa.Verify(key.pq, message, prefix[HeaderSize+ed25519.SignatureSize:], &mldsa.Options{Context: context}); err != nil {
		return ErrInvalidSignature
	}
	return nil
}

// Verify authenticates a frame and returns its payload as a view of frame.
func Verify(frame []byte, role, purpose byte, key *PublicKey) ([]byte, error) {
	if len(frame) < PrefixSize {
		return nil, ErrInvalidFrame
	}
	payload := frame[PrefixSize:]
	if err := VerifyParts(frame[:PrefixSize], payload, role, purpose, key); err != nil {
		return nil, err
	}
	return payload, nil
}
