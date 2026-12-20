package c2

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	implantMTLS "github.com/bishopfox/sliver/implant/sliver/source/transports/mtls"
	implantWG "github.com/bishopfox/sliver/implant/sliver/source/transports/wireguard"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	serverCrypto "github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/protobuf/proto"
)

var testEnvelopeSigningSeed = base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))

func newImplantSignedEnvelopeFrame(t *testing.T, signingSeed string, envelope *sliverpb.Envelope) ([]byte, [32]byte, *signatures.PublicKey) {
	t.Helper()
	seed, err := base64.RawStdEncoding.Strict().DecodeString(signingSeed)
	if err != nil {
		t.Fatal(err)
	}
	key, err := signatures.NewPrivateKey(seed, bytes.Repeat([]byte{0x24}, 32))
	if err != nil {
		t.Fatal(err)
	}
	data, err := proto.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := key.Sign(signatures.RoleImplant, signatures.PurposeEnvelope, data)
	if err != nil {
		t.Fatal(err)
	}
	return frame, key.PublicKey().ID(), key.PublicKey()
}

func storeImplantSigKey(t *testing.T, keyID [32]byte, public *signatures.PublicKey) {
	t.Helper()
	id := hex.EncodeToString(keyID[:])
	build := &models.ImplantBuild{Name: "test-pq-signer-" + id, EnvelopeSigningKeyID: id,
		EnvelopeSignatureSuite:   signatures.SuiteEd25519MLDSA65,
		EnvelopeSigningPublicKey: base64.RawStdEncoding.EncodeToString(public.Bytes())}
	if err := db.Session().Create(build).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Session().Delete(build) })
}

func newServerSignedEnvelopeFrame(t *testing.T, envelope *sliverpb.Envelope) []byte {
	t.Helper()
	data, err := proto.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := serverCrypto.EnvelopeServerSign(data, signatures.PurposeEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestStreamEnvelopeHybridSignatures(t *testing.T) {
	readers := []struct {
		name   string
		server bool
		read   func(net.Conn) (*sliverpb.Envelope, error)
	}{
		{"mtls_server", true, socketReadEnvelope}, {"wg_server", true, socketWGReadEnvelope},
		{"mtls_implant", false, func(c net.Conn) (*sliverpb.Envelope, error) { return implantMTLS.ReadEnvelope(c) }},
		{"wg_implant", false, implantWG.ReadEnvelope},
	}
	cases := []struct {
		name   string
		mutate func([]byte) []byte
		valid  bool
	}{
		{"valid", func(b []byte) []byte { return b }, true},
		{"ed25519_signature", func(b []byte) []byte { b[signatures.HeaderSize] ^= 1; return b }, false},
		{"mldsa_signature", func(b []byte) []byte { b[signatures.HeaderSize+64] ^= 1; return b }, false},
		{"payload", func(b []byte) []byte { b[signatures.PrefixSize] ^= 1; return b }, false},
		{"key_id", func(b []byte) []byte { b[8] ^= 1; return b }, false},
		{"version", func(b []byte) []byte { b[4]++; return b }, false},
		{"suite", func(b []byte) []byte { b[5]++; return b }, false},
		{"role", func(b []byte) []byte { b[6] ^= 3; return b }, false},
		{"purpose", func(b []byte) []byte { b[7] = signatures.PurposeBootstrap; return b }, false},
		{"truncated_header", func(b []byte) []byte { return b[:signatures.HeaderSize-1] }, false},
		{"truncated_signature", func(b []byte) []byte { return b[:signatures.PrefixSize-1] }, false},
		{"truncated_payload", func(b []byte) []byte { return b[:len(b)-1] }, false},
	}
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					want := &sliverpb.Envelope{Type: sliverpb.MsgPing, Data: []byte("hybrid envelope")}
					var frame []byte
					if reader.server {
						var keyID [32]byte
						var public *signatures.PublicKey
						frame, keyID, public = newImplantSignedEnvelopeFrame(t, testEnvelopeSigningSeed, want)
						storeImplantSigKey(t, keyID, public)
					} else {
						frame = newServerSignedEnvelopeFrame(t, want)
					}
					frame = tc.mutate(frame)
					server, client := net.Pipe()
					defer func() { _ = server.Close() }()
					defer func() { _ = client.Close() }()
					go func() {
						defer func() { _ = client.Close() }()
						_, _ = client.Write(frame)
					}()
					got, err := reader.read(server)
					if tc.valid {
						if err != nil {
							t.Fatal(err)
						}
						if !proto.Equal(got, want) {
							t.Fatalf("unexpected envelope: %v", got)
						}
					} else if err == nil {
						t.Fatal("accepted invalid hybrid envelope")
					}
					if tc.name == "truncated_signature" && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
						t.Fatalf("expected EOF, got %v", err)
					}
				})
			}
		})
	}
}

func TestImplantSignatureLookupUsesPublicRecord(t *testing.T) {
	_, id, key := newImplantSignedEnvelopeFrame(t, testEnvelopeSigningSeed, &sliverpb.Envelope{Type: sliverpb.MsgPing})
	storeImplantSigKey(t, id, key)
	got, err := lookupImplantSigKey(id)
	if err != nil || !bytes.Equal(got.Bytes(), key.Bytes()) {
		t.Fatalf("public-only lookup failed: %v", err)
	}
	if err := db.Session().Where("envelope_signing_key_id = ?", hex.EncodeToString(id[:])).Delete(&models.ImplantBuild{}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := lookupImplantSigKey(id); err == nil {
		t.Fatal("removed signing identity still accepted")
	}
}

func TestStreamEnvelopePinsSigningIdentity(t *testing.T) {
	identity := &envelopeIdentity{}
	for i, seed := range []byte{0x42, 0x42, 0x43} {
		frame, id, key := newImplantSignedEnvelopeFrame(t, base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{seed}, 32)), &sliverpb.Envelope{Type: sliverpb.MsgPing})
		if i != 1 {
			storeImplantSigKey(t, id, key)
		}
		_, err := readSignedEnvelopeForIdentity(bytes.NewReader(frame), identity)
		if i < 2 && err != nil {
			t.Fatal(err)
		}
		if i == 2 && err == nil {
			t.Fatal("accepted a different signing identity on the same connection")
		}
	}
}
