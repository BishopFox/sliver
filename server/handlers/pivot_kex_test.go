package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/protobuf/proto"
)

func TestPivotOriginBootstrapUsesHybridKeyExchange(t *testing.T) {
	serverKeyPair := cryptography.HybridServerKeyPair()
	peerKeyPair, err := cryptography.RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	authSecret := make([]byte, 32)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatal(err)
	}
	encodedAuth := base64.RawStdEncoding.EncodeToString(authSecret)
	serverPublic, err := cryptography.EnvelopeServerPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	var edSigningSeed, pqSigningSeed [32]byte
	if _, err := rand.Read(edSigningSeed[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(pqSigningSeed[:]); err != nil {
		t.Fatal(err)
	}
	implantCrypto.SetSecrets(peerKeyPair.Public, peerKeyPair.Private, "", serverKeyPair.Public, encodedAuth, "", "")
	implantCrypto.SetEnvelopeSecrets(base64.RawStdEncoding.EncodeToString(edSigningSeed[:]), base64.RawStdEncoding.EncodeToString(pqSigningSeed[:]), serverPublic)
	digest := sha256.Sum256([]byte(peerKeyPair.Public))
	build := &models.ImplantBuild{
		Name:                  "test-pivot-hybrid-" + hex.EncodeToString(digest[:]),
		PeerPublicKey:         peerKeyPair.Public,
		PeerPublicKeyDigest:   hex.EncodeToString(digest[:]),
		HybridServerPublicKey: serverKeyPair.Public,
		KeyExchangeAuthSecret: encodedAuth,
	}
	if err := db.Session().Create(build).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Session().Delete(build) })

	wire, implantSessionKey, err := implantCrypto.NewKeyExchange()
	if err != nil {
		t.Fatal(err)
	}
	immediate := core.NewImplantConnection("mtls", "direct")
	t.Cleanup(immediate.Close)
	peers := []*sliverpb.PivotPeer{{PeerID: 1, Name: "origin"}, {PeerID: 2, Name: "relay"}}
	payload, err := proto.Marshal(&sliverpb.PivotServerKeyExchange{SessionKey: wire})
	if err != nil {
		t.Fatal(err)
	}
	peerWire, err := proto.Marshal(&sliverpb.PivotPeerEnvelope{
		Type: sliverpb.MsgPivotServerKeyExchange, Peers: peers, Data: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	response := pivotPeerEnvelopeHandler(immediate, peerWire)
	assertPivotOriginBootstrapResponse(t, response, implantSessionKey, immediate)
}

func assertPivotOriginBootstrapResponse(t *testing.T, response *sliverpb.Envelope, sessionKey [32]byte, immediate *core.ImplantConnection) {
	t.Helper()
	if response == nil || response.Type != sliverpb.MsgPivotPeerEnvelope {
		t.Fatal("pivot origin bootstrap returned no peer response")
	}
	peerResponse := &sliverpb.PivotPeerEnvelope{}
	if err := proto.Unmarshal(response.Data, peerResponse); err != nil {
		t.Fatal(err)
	}
	clearResponse, err := implantCrypto.NewCipherContext(sessionKey).DecryptBootstrap(peerResponse.Data)
	if err != nil {
		t.Fatalf("origin could not decrypt pivot bootstrap response: %v", err)
	}
	inner := &sliverpb.Envelope{}
	if err := proto.Unmarshal(clearResponse, inner); err != nil {
		t.Fatal(err)
	}
	if inner.Type != sliverpb.MsgPivotServerKeyExchange {
		t.Fatalf("pivot bootstrap response type = %d", inner.Type)
	}
	keyExchangeResponse := &sliverpb.PivotServerKeyExchange{}
	if err := proto.Unmarshal(inner.Data, keyExchangeResponse); err != nil {
		t.Fatal(err)
	}
	pivotID, err := uuidFromBytes(keyExchangeResponse.SessionKey)
	if err != nil {
		t.Fatalf("pivot bootstrap returned invalid session ID: %v", err)
	}
	stored, ok := core.PivotSessions.Load(pivotID.String())
	if !ok || stored.(*core.Pivot).ImmediateImplantConn != immediate {
		t.Fatal("pivot origin bootstrap did not bind its session to the immediate connection")
	}
	t.Cleanup(func() { core.ClosePivotSession(pivotID.String()) })
}
