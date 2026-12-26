package signatures

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/binary"
	"math"
	"testing"
)

func testKey(t *testing.T, seed byte) *PrivateKey {
	t.Helper()
	key, err := NewPrivateKey(bytes.Repeat([]byte{seed}, SeedSize), bytes.Repeat([]byte{seed + 1}, SeedSize))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestFrameRoundTrip(t *testing.T) {
	key := testKey(t, 1)
	public, err := ParsePublicKey(key.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if public.ID() != key.PublicKey().ID() {
		t.Fatal("public key round trip changed its identifier")
	}
	for _, role := range []byte{RoleServer, RoleImplant} {
		for _, purpose := range []byte{PurposeEnvelope, PurposeCiphertext, PurposeBootstrap, PurposePeerKey} {
			for _, payload := range [][]byte{nil, []byte("serialized protobuf bytes\x00\xff"), bytes.Repeat([]byte{0x7f}, 4096)} {
				frame, err := key.Sign(role, purpose, payload)
				if err != nil {
					t.Fatal(err)
				}
				if len(frame) != PrefixSize+len(payload) {
					t.Fatal("unexpected signed frame length")
				}
				header, err := ParseHeader(frame[:HeaderSize], role, purpose, uint32(len(payload)))
				if err != nil || header.PayloadLength != uint32(len(payload)) || header.KeyID != public.ID() {
					t.Fatalf("header mismatch: %v", err)
				}
				got, err := Verify(frame, role, purpose, public)
				if err != nil || !bytes.Equal(got, payload) {
					t.Fatalf("frame round trip failed: %v", err)
				}
			}
		}
	}
}

func TestFrameRequiresBothSignaturesAndExactTranscript(t *testing.T) {
	key := testKey(t, 3)
	frame, err := key.Sign(RoleServer, PurposeEnvelope, []byte("protobuf envelope"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		alter   func([]byte)
		role    byte
		purpose byte
	}{
		{"ed25519", func(f []byte) { f[HeaderSize] ^= 1 }, RoleServer, PurposeEnvelope},
		{"mldsa65", func(f []byte) { f[HeaderSize+ed25519.SignatureSize] ^= 1 }, RoleServer, PurposeEnvelope},
		{"payload", func(f []byte) { f[PrefixSize] ^= 1 }, RoleServer, PurposeEnvelope},
		{"key-id", func(f []byte) { f[8] ^= 1 }, RoleServer, PurposeEnvelope},
		{"signed-role", func(f []byte) { f[6] = RoleImplant }, RoleImplant, PurposeEnvelope},
		{"signed-purpose", func(f []byte) { f[7] = PurposePeerKey }, RoleServer, PurposePeerKey},
		{"expected-role", func([]byte) {}, RoleImplant, PurposeEnvelope},
		{"expected-purpose", func([]byte) {}, RoleServer, PurposeCiphertext},
		{"signature-domain", func(f []byte) {
			copy(f[HeaderSize:], ed25519.Sign(key.ed, f[PrefixSize:]))
		}, RoleServer, PurposeEnvelope},
		{"mldsa-context", func(f []byte) {
			signature, err := key.pq.Sign(nil, signedMessage(f[:HeaderSize], f[PrefixSize:]), &mldsa.Options{Context: "different-purpose"})
			if err != nil {
				t.Fatal(err)
			}
			copy(f[HeaderSize+ed25519.SignatureSize:PrefixSize], signature)
		}, RoleServer, PurposeEnvelope},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed := bytes.Clone(frame)
			tc.alter(changed)
			if _, err := Verify(changed, tc.role, tc.purpose, key.PublicKey()); err == nil {
				t.Fatal("accepted an invalid frame")
			}
		})
	}
	if _, err := Verify(frame, RoleServer, PurposeEnvelope, testKey(t, 7).PublicKey()); err == nil {
		t.Fatal("accepted a different signing identity")
	}
}

func TestFrameRejectsMalformedEncoding(t *testing.T) {
	key := testKey(t, 9)
	frame, err := key.Sign(RoleImplant, PurposeEnvelope, []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	for _, length := range []int{0, 4, HeaderSize - 1, HeaderSize, PrefixSize - 1, len(frame) - 1} {
		if _, err := Verify(frame[:length], RoleImplant, PurposeEnvelope, key.PublicKey()); err == nil {
			t.Fatalf("accepted frame truncated to %d bytes", length)
		}
	}
	if _, err := Verify(append(bytes.Clone(frame), 0), RoleImplant, PurposeEnvelope, key.PublicKey()); err == nil {
		t.Fatal("accepted trailing bytes")
	}
	for _, index := range []int{0, 4, 5, 6, 7} {
		header := bytes.Clone(frame[:HeaderSize])
		header[index] = 0xff
		if _, err := ParseHeader(header, RoleImplant, PurposeEnvelope, math.MaxUint32); err == nil {
			t.Fatalf("accepted invalid header field at %d", index)
		}
	}
	header := bytes.Clone(frame[:HeaderSize])
	binary.LittleEndian.PutUint32(header[40:], math.MaxUint32)
	if _, err := ParseHeader(header, RoleImplant, PurposeEnvelope, 1024); err == nil {
		t.Fatal("accepted payload length exceeding the configured limit")
	}
	if _, err := ParseHeader(append(header, 0), RoleImplant, PurposeEnvelope, math.MaxUint32); err == nil {
		t.Fatal("accepted an oversized fixed header")
	}
	for _, rolePurpose := range [][2]byte{
		{0, PurposeEnvelope},
		{RoleServer, 0},
		{RoleServer, 255},
	} {
		if _, err := key.Sign(rolePurpose[0], rolePurpose[1], nil); err == nil {
			t.Fatal("signed with an unsupported role or purpose")
		}
	}
}

func TestKeyValidationAndCopies(t *testing.T) {
	key := testKey(t, 11)
	for _, length := range []int{0, SeedSize - 1, SeedSize + 1} {
		if _, err := NewPrivateKey(make([]byte, length), make([]byte, SeedSize)); err == nil {
			t.Fatal("accepted an invalid Ed25519 seed")
		}
		if _, err := NewPrivateKey(make([]byte, SeedSize), make([]byte, length)); err == nil {
			t.Fatal("accepted an invalid ML-DSA seed")
		}
	}
	for _, length := range []int{0, PublicKeySize - 1, PublicKeySize + 1} {
		if _, err := ParsePublicKey(make([]byte, length)); err == nil {
			t.Fatal("accepted an invalid public key length")
		}
	}
	encoded := key.PublicKey().Bytes()
	public, err := ParsePublicKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	before := public.Bytes()
	clear(encoded)
	if !bytes.Equal(before, public.Bytes()) {
		t.Fatal("public key retained mutable input")
	}
	returned := public.Bytes()
	clear(returned)
	if !bytes.Equal(before, public.Bytes()) {
		t.Fatal("public key exposed mutable internal bytes")
	}
	if _, err := (*PrivateKey)(nil).Sign(RoleServer, PurposeEnvelope, nil); err == nil {
		t.Fatal("signed with a nil private key")
	}
	if err := VerifyParts(make([]byte, PrefixSize), nil, RoleServer, PurposeEnvelope, nil); err == nil {
		t.Fatal("verified with a nil public key")
	}
}
