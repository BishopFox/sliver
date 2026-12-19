package generate

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
)

func TestGenerateConfigPersistsIndependentHybridSecrets(t *testing.T) {
	certs.SetupCAs()
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	name := "test-hybrid-build-" + hex.EncodeToString(nonce)
	config := &clientpb.ImplantConfig{GOOS: "linux", GOARCH: "amd64"}
	build, err := GenerateConfig(name, config)
	if err != nil {
		t.Fatal(err)
	}
	if build.HybridServerPublicKey != cryptography.HybridServerKeyPair().Public {
		t.Fatal("build did not pin the server hybrid public key")
	}
	if build.PeerPublicKey == "" || build.PeerPrivateKey == "" {
		t.Fatal("build did not generate a hybrid peer key pair")
	}
	ciphertext, err := cryptography.HybridEncrypt(build.PeerPublicKey, []byte("peer material"), "sliver-build-test")
	if err != nil {
		t.Fatalf("generated peer public key is invalid: %v", err)
	}
	plaintext, err := cryptography.HybridDecrypt(build.PeerPrivateKey, ciphertext, "sliver-build-test")
	if err != nil || !bytes.Equal(plaintext, []byte("peer material")) {
		t.Fatalf("generated peer private key does not match public key: %v", err)
	}
	assertIndependentHybridSecrets(t, build)

	saved, err := db.SaveImplantBuild(build)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Session().Where("name = ?", name).Delete(&models.ImplantBuild{}) })
	reloaded, err := db.ImplantBuildByName(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		name string
		want string
		got  string
	}{
		{"hybrid server public key", saved.HybridServerPublicKey, reloaded.HybridServerPublicKey},
		{"hybrid peer public key", saved.PeerPublicKey, reloaded.PeerPublicKey},
		{"hybrid peer private key", saved.PeerPrivateKey, reloaded.PeerPrivateKey},
		{"authentication secret", saved.KeyExchangeAuthSecret, reloaded.KeyExchangeAuthSecret},
		{"envelope signing seed", saved.EnvelopeSigningSeed, reloaded.EnvelopeSigningSeed},
	} {
		if item.want == "" || item.got != item.want {
			t.Fatalf("%s was not preserved by database round trip", item.name)
		}
	}
}

func assertIndependentHybridSecrets(t *testing.T, build *clientpb.ImplantBuild) {
	t.Helper()
	var auth, signing []byte
	for _, item := range []struct {
		name  string
		value string
		out   *[]byte
	}{
		{"authentication secret", build.KeyExchangeAuthSecret, &auth},
		{"envelope signing seed", build.EnvelopeSigningSeed, &signing},
	} {
		decoded, err := base64.RawStdEncoding.Strict().DecodeString(item.value)
		if err != nil || len(decoded) != 32 {
			t.Fatalf("%s is not a 32-byte raw-base64 secret: %v", item.name, err)
		}
		*item.out = decoded
	}
	if bytes.Equal(auth, signing) {
		t.Fatal("authentication and signing secrets must be independent")
	}
}
