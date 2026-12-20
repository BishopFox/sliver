package generate

import (
	"bytes"
	"crypto/hpke"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

func envelopeMaterialFixture(t *testing.T) (*clientpb.ImplantBuild, *signatures.PrivateKey) {
	t.Helper()
	edSeed := bytes.Repeat([]byte{0x41}, signatures.SeedSize)
	pqSeed := bytes.Repeat([]byte{0x52}, signatures.SeedSize)
	private, err := signatures.NewPrivateKey(edSeed, pqSeed)
	if err != nil {
		t.Fatal(err)
	}
	server, err := signatures.NewPrivateKey(bytes.Repeat([]byte{0x63}, signatures.SeedSize), bytes.Repeat([]byte{0x74}, signatures.SeedSize))
	if err != nil {
		t.Fatal(err)
	}
	peerKey, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	peer := base64.RawStdEncoding.EncodeToString(peerKey.PublicKey().Bytes())
	certificate, err := server.Sign(signatures.RoleServer, signatures.PurposePeerKey, []byte(peer))
	if err != nil {
		t.Fatal(err)
	}
	id := private.PublicKey().ID()
	return &clientpb.ImplantBuild{
		EnvelopeSignatureSuite:   signatures.SuiteEd25519MLDSA65,
		EnvelopeSigningSeed:      base64.RawStdEncoding.EncodeToString(edSeed),
		EnvelopePQSigningSeed:    base64.RawStdEncoding.EncodeToString(pqSeed),
		EnvelopeSigningPublicKey: base64.RawStdEncoding.EncodeToString(private.PublicKey().Bytes()),
		EnvelopeSigningKeyID:     hex.EncodeToString(id[:]),
		EnvelopeServerPublicKey:  base64.RawStdEncoding.EncodeToString(server.PublicKey().Bytes()),
		PeerPublicKey:            peer,
		PeerPublicKeySignature:   base64.RawStdEncoding.EncodeToString(certificate),
	}, server
}

func TestValidateEnvelopeSigningMaterial(t *testing.T) {
	valid, _ := envelopeMaterialFixture(t)
	before := proto.Clone(valid)
	if err := validateEnvelopeSigningMaterial(valid); err != nil {
		t.Fatalf("valid prepared material was rejected: %v", err)
	}
	if !proto.Equal(before, valid) {
		t.Fatal("validation changed the prepared material")
	}
	if err := validateEnvelopeSigningMaterial(nil); err == nil {
		t.Fatal("accepted missing prepared material")
	}
}

func TestValidateEnvelopeSigningMaterialRejectsIncompleteOrInconsistentKeys(t *testing.T) {
	valid, _ := envelopeMaterialFixture(t)
	for name, alter := range map[string]func(*clientpb.ImplantBuild){
		"missing-suite":          func(b *clientpb.ImplantBuild) { b.EnvelopeSignatureSuite = 0 },
		"unsupported-suite":      func(b *clientpb.ImplantBuild) { b.EnvelopeSignatureSuite = 2 },
		"missing-ed25519-seed":   func(b *clientpb.ImplantBuild) { b.EnvelopeSigningSeed = "" },
		"malformed-ed25519-seed": func(b *clientpb.ImplantBuild) { b.EnvelopeSigningSeed = "!" },
		"short-ed25519-seed": func(b *clientpb.ImplantBuild) {
			b.EnvelopeSigningSeed = base64.RawStdEncoding.EncodeToString(make([]byte, 31))
		},
		"missing-mldsa-seed":   func(b *clientpb.ImplantBuild) { b.EnvelopePQSigningSeed = "" },
		"malformed-mldsa-seed": func(b *clientpb.ImplantBuild) { b.EnvelopePQSigningSeed = "!" },
		"long-mldsa-seed": func(b *clientpb.ImplantBuild) {
			b.EnvelopePQSigningSeed = base64.RawStdEncoding.EncodeToString(make([]byte, 33))
		},
		"different-ed25519-seed": func(b *clientpb.ImplantBuild) {
			b.EnvelopeSigningSeed = base64.RawStdEncoding.EncodeToString(make([]byte, 32))
		},
		"different-mldsa-seed": func(b *clientpb.ImplantBuild) {
			b.EnvelopePQSigningSeed = base64.RawStdEncoding.EncodeToString(make([]byte, 32))
		},
		"missing-signing-public":     func(b *clientpb.ImplantBuild) { b.EnvelopeSigningPublicKey = "" },
		"malformed-signing-public":   func(b *clientpb.ImplantBuild) { b.EnvelopeSigningPublicKey = "!" },
		"different-signing-public":   func(b *clientpb.ImplantBuild) { b.EnvelopeSigningPublicKey = b.EnvelopeServerPublicKey },
		"missing-key-id":             func(b *clientpb.ImplantBuild) { b.EnvelopeSigningKeyID = "" },
		"wrong-key-id":               func(b *clientpb.ImplantBuild) { b.EnvelopeSigningKeyID = hex.EncodeToString(make([]byte, 32)) },
		"missing-server-pin":         func(b *clientpb.ImplantBuild) { b.EnvelopeServerPublicKey = "" },
		"malformed-server-pin":       func(b *clientpb.ImplantBuild) { b.EnvelopeServerPublicKey = "!" },
		"wrong-server-pin":           func(b *clientpb.ImplantBuild) { b.EnvelopeServerPublicKey = b.EnvelopeSigningPublicKey },
		"missing-peer-certificate":   func(b *clientpb.ImplantBuild) { b.PeerPublicKeySignature = "" },
		"malformed-peer-certificate": func(b *clientpb.ImplantBuild) { b.PeerPublicKeySignature = "!" },
		"classical-only-peer-certificate": func(b *clientpb.ImplantBuild) {
			b.PeerPublicKeySignature = base64.RawStdEncoding.EncodeToString(make([]byte, 74))
		},
		"missing-peer":   func(b *clientpb.ImplantBuild) { b.PeerPublicKey = "" },
		"different-peer": func(b *clientpb.ImplantBuild) { b.PeerPublicKey += "different" },
	} {
		t.Run(name, func(t *testing.T) {
			build := proto.Clone(valid).(*clientpb.ImplantBuild)
			alter(build)
			if err := validateEnvelopeSigningMaterial(build); err == nil {
				t.Fatal("accepted invalid prepared material")
			}
		})
	}
}

func TestValidateEnvelopeSigningMaterialBindsCertificateRolePurposeAndBothSignatures(t *testing.T) {
	valid, server := envelopeMaterialFixture(t)
	for _, rolePurpose := range [][2]byte{{signatures.RoleImplant, signatures.PurposePeerKey}, {signatures.RoleServer, signatures.PurposeEnvelope}} {
		frame, err := server.Sign(rolePurpose[0], rolePurpose[1], []byte(valid.PeerPublicKey))
		if err != nil {
			t.Fatal(err)
		}
		build := proto.Clone(valid).(*clientpb.ImplantBuild)
		build.PeerPublicKeySignature = base64.RawStdEncoding.EncodeToString(frame)
		if err := validateEnvelopeSigningMaterial(build); err == nil {
			t.Fatal("accepted a certificate for the wrong role or purpose")
		}
	}
	frame, err := base64.RawStdEncoding.DecodeString(valid.PeerPublicKeySignature)
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{signatures.HeaderSize, signatures.HeaderSize + 64} {
		changed := bytes.Clone(frame)
		changed[offset] ^= 1
		build := proto.Clone(valid).(*clientpb.ImplantBuild)
		build.PeerPublicKeySignature = base64.RawStdEncoding.EncodeToString(changed)
		if err := validateEnvelopeSigningMaterial(build); err == nil {
			t.Fatal("accepted a certificate without both valid signatures")
		}
	}
}
