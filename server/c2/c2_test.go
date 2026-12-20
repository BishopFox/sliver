package c2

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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"os"
	"testing"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
)

var (
	serverHybridKeyPair *cryptography.HybridKeyPair
)

func TestMain(m *testing.M) {
	implantBuild := setup()
	code1 := m.Run()
	cleanup(implantBuild)
	os.Exit(code1)
}

func setup() *models.ImplantBuild {
	certs.SetupCAs()
	var err error
	serverHybridKeyPair = cryptography.HybridServerKeyPair()
	peerHybridKeyPair, err := cryptography.RandomHybridKeyPair()
	if err != nil {
		panic(err)
	}
	authSecret := make([]byte, 32)
	if _, err := rand.Read(authSecret); err != nil {
		panic(err)
	}
	signingSeed := make([]byte, 32)
	if _, err := rand.Read(signingSeed); err != nil {
		panic(err)
	}
	authSecretString := base64.RawStdEncoding.EncodeToString(authSecret)
	signingSeedString := base64.RawStdEncoding.EncodeToString(signingSeed)
	pqSeed, signingPublic, signingID, serverPublic := setupTestEnvelopeSigning(signingSeedString)
	peerSignature, err := cryptography.EnvelopeServerSignPeerKey([]byte(peerHybridKeyPair.Public))
	if err != nil {
		panic(err)
	}
	implantCrypto.SetSecrets(
		peerHybridKeyPair.Public,
		peerHybridKeyPair.Private,
		peerSignature,
		serverHybridKeyPair.Public,
		authSecretString,
		signingSeedString,
		"",
	)

	digest := sha256.Sum256([]byte(peerHybridKeyPair.Public))
	publicKeyDigest := hex.EncodeToString(digest[:])
	implantBuild := &models.ImplantBuild{
		Name:                  "test-" + publicKeyDigest,
		PeerPublicKey:         peerHybridKeyPair.Public,
		PeerPublicKeyDigest:   publicKeyDigest,
		PeerPrivateKey:        peerHybridKeyPair.Private,
		HybridServerPublicKey: serverHybridKeyPair.Public,
		KeyExchangeAuthSecret: authSecretString,
		EnvelopeSigningSeed:   signingSeedString,
		EnvelopePQSigningSeed: pqSeed, EnvelopeSigningPublicKey: signingPublic,
		EnvelopeSigningKeyID: signingID, EnvelopeServerPublicKey: serverPublic,
		EnvelopeSignatureSuite: signatures.SuiteEd25519MLDSA65,
	}
	if err := db.Session().Create(implantBuild).Error; err != nil {
		panic(err)
	}
	return implantBuild
}

func cleanup(implantBuild *models.ImplantBuild) {
	if implantBuild != nil {
		db.Session().Delete(implantBuild)
	}
}

// setupTestEnvelopeSigning installs independent test keys and returns their
// persisted representation. It is also used by DNS E2E fixture provisioning.
func setupTestEnvelopeSigning(edSeed string) (string, string, string, string) {
	var pqSeed [32]byte
	if _, err := rand.Read(pqSeed[:]); err != nil {
		panic(err)
	}
	ed, err := base64.RawStdEncoding.Strict().DecodeString(edSeed)
	if err != nil {
		panic(err)
	}
	key, err := signatures.NewPrivateKey(ed, pqSeed[:])
	if err != nil {
		panic(err)
	}
	serverPublic, err := cryptography.EnvelopeServerPublicKey()
	if err != nil {
		panic(err)
	}
	pqEncoded := base64.RawStdEncoding.EncodeToString(pqSeed[:])
	implantCrypto.SetEnvelopeSecrets(edSeed, pqEncoded, serverPublic)
	id := key.PublicKey().ID()
	return pqEncoded, base64.RawStdEncoding.EncodeToString(key.PublicKey().Bytes()), hex.EncodeToString(id[:]), serverPublic
}
