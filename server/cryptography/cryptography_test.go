package cryptography

/*
	Sliver Implant Framework
	Copyright (C) 2020  Bishop Fox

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
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	insecureRand "math/rand"
	"os"
	"sync"
	"testing"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/util/minisign"
)

var (
	sample1 = randomData()
	sample2 = randomData()

	serverHybridKeyPair      *HybridKeyPair
	implantPeerHybridKeyPair *HybridKeyPair
	keyExchangeAuthSecret    string
)

func randomData() []byte {
	buf := make([]byte, insecureRand.Intn(256)+10)
	rand.Read(buf)
	return buf
}

func TestMain(m *testing.M) {
	setup()
	os.Exit(m.Run())
}

func setup() {
	var err error
	serverHybridKeyPair, err = RandomHybridKeyPair()
	if err != nil {
		panic(err)
	}
	implantPeerHybridKeyPair, err = RandomHybridKeyPair()
	if err != nil {
		panic(err)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic(err)
	}
	keyExchangeAuthSecret = base64.RawStdEncoding.EncodeToString(secret)
	if _, err := rand.Read(secret); err != nil {
		panic(err)
	}
	edSigningSeed := base64.RawStdEncoding.EncodeToString(secret)
	if _, err := rand.Read(secret); err != nil {
		panic(err)
	}
	pqSigningSeed := base64.RawStdEncoding.EncodeToString(secret)
	peerSignature, err := EnvelopeServerSignPeerKey([]byte(implantPeerHybridKeyPair.Public))
	if err != nil {
		panic(err)
	}
	serverPublic, err := EnvelopeServerPublicKey()
	if err != nil {
		panic(err)
	}
	implantCrypto.SetSecrets(
		implantPeerHybridKeyPair.Public,
		implantPeerHybridKeyPair.Private,
		peerSignature,
		serverHybridKeyPair.Public,
		keyExchangeAuthSecret,
		edSigningSeed,
		MinisignServerPublicKey(),
	)
	implantCrypto.SetEnvelopeSecrets(edSigningSeed, pqSigningSeed, serverPublic)
}

func TestHybridEncryptDecrypt(t *testing.T) {
	encrypted, err := HybridEncrypt(serverHybridKeyPair.Public, sample1, "sliver-test-hybrid")
	if err != nil {
		t.Fatal(err)
	}
	decrypted, err := HybridDecrypt(serverHybridKeyPair.Private, encrypted, "sliver-test-hybrid")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sample1, decrypted) {
		t.Fatal("hybrid round trip changed the plaintext")
	}
}

func TestHybridServerKeyPairPersists(t *testing.T) {
	first := HybridServerKeyPair()
	second := HybridServerKeyPair()
	if first.Public == "" || first.Private == "" || *first != *second {
		t.Fatal("server hybrid key pair changed between database reads")
	}
	message := []byte("persistent recipient")
	ciphertext, err := HybridEncrypt(first.Public, message, "sliver-test-persistence")
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := HybridDecrypt(second.Private, ciphertext, "sliver-test-persistence")
	if err != nil || !bytes.Equal(plaintext, message) {
		t.Fatalf("reloaded server hybrid key could not decrypt: %v", err)
	}
}

func TestHybridDecryptRejectsTamperingWrongKeyAndContext(t *testing.T) {
	encrypted, err := HybridEncrypt(serverHybridKeyPair.Public, sample1, "sliver-test-hybrid")
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Clone(encrypted)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := HybridDecrypt(serverHybridKeyPair.Private, tampered, "sliver-test-hybrid"); err == nil {
		t.Fatal("hybrid decryption accepted altered ciphertext")
	}
	other, err := RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HybridDecrypt(other.Private, encrypted, "sliver-test-hybrid"); err == nil {
		t.Fatal("hybrid decryption accepted the wrong private key")
	}
	if _, err := HybridDecrypt(serverHybridKeyPair.Private, encrypted, "sliver-test-other-context"); err == nil {
		t.Fatal("hybrid decryption accepted the wrong context")
	}
}

func TestKeyExchangeRoundTrip(t *testing.T) {
	wire, implantKey, err := implantCrypto.NewKeyExchange()
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) != 1233 {
		t.Fatalf("key-exchange wire length = %d, want 1233", len(wire))
	}
	wantDigest := sha256.Sum256([]byte(implantPeerHybridKeyPair.Public))
	if !bytes.Equal(wire[:32], wantDigest[:]) {
		t.Fatal("key exchange did not identify the implant build")
	}
	if wire[32] != 1 {
		t.Fatalf("key-exchange version = %d, want 1", wire[32])
	}
	serverKey, err := OpenKeyExchange(serverHybridKeyPair.Private, keyExchangeAuthSecret, wire)
	if err != nil {
		t.Fatal(err)
	}
	if implantKey != serverKey {
		t.Fatal("implant and server derived different session keys")
	}
}

func TestKeyExchangeRejectsTamperingAndWrongSecrets(t *testing.T) {
	wire, _, err := implantCrypto.NewKeyExchange()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"build digest", func(w []byte) { w[0] ^= 1 }},
		{"version", func(w []byte) { w[32] ^= 1 }},
		{"encapsulation", func(w []byte) { w[100] ^= 1 }},
		{"ciphertext", func(w []byte) { w[len(w)-33] ^= 1 }},
		{"authentication tag", func(w []byte) { w[len(w)-1] ^= 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := bytes.Clone(wire)
			tc.mutate(changed)
			if _, err := OpenKeyExchange(serverHybridKeyPair.Private, keyExchangeAuthSecret, changed); err == nil {
				t.Fatal("accepted a modified key exchange")
			}
		})
	}
	otherSecret := make([]byte, 32)
	if _, err := rand.Read(otherSecret); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenKeyExchange(serverHybridKeyPair.Private, base64.RawStdEncoding.EncodeToString(otherSecret), wire); err == nil {
		t.Fatal("accepted the wrong authentication secret")
	}
	otherKey, err := RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenKeyExchange(otherKey.Private, keyExchangeAuthSecret, wire); err == nil {
		t.Fatal("accepted the wrong server private key")
	}
	for _, truncated := range [][]byte{nil, wire[:32], wire[:len(wire)-1]} {
		if _, err := OpenKeyExchange(serverHybridKeyPair.Private, keyExchangeAuthSecret, truncated); err == nil {
			t.Fatalf("accepted truncated key exchange of %d bytes", len(truncated))
		}
	}
}

func TestKeyExchangeRejectsReplay(t *testing.T) {
	wire, _, err := implantCrypto.NewKeyExchange()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenKeyExchange(serverHybridKeyPair.Private, keyExchangeAuthSecret, wire); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenKeyExchange(serverHybridKeyPair.Private, keyExchangeAuthSecret, wire); err == nil {
		t.Fatal("accepted replayed key exchange")
	}
}

func TestInvalidKeyExchangeDoesNotPoisonReplayHistory(t *testing.T) {
	otherSecret := make([]byte, 32)
	if _, err := rand.Read(otherSecret); err != nil {
		t.Fatal(err)
	}
	otherKey, err := RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		privateKey string
		authSecret string
	}{
		{"wrong authentication secret", serverHybridKeyPair.Private, base64.RawStdEncoding.EncodeToString(otherSecret)},
		{"wrong server private key", otherKey.Private, keyExchangeAuthSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, _, err := implantCrypto.NewKeyExchange()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := OpenKeyExchange(tc.privateKey, tc.authSecret, wire); err == nil {
				t.Fatal("accepted the wrong secret")
			}
			if _, err := OpenKeyExchange(serverHybridKeyPair.Private, keyExchangeAuthSecret, wire); err != nil {
				t.Fatalf("failed exchange poisoned its valid retry: %v", err)
			}
		})
	}
}

func TestHybridPeerKeyExchangeRoundTrip(t *testing.T) {
	sender, err := RandomHybridKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	recipientPublic := []byte(implantPeerHybridKeyPair.Public)
	recipientSignature, err := EnvelopeServerSignPeerKey(recipientPublic)
	if err != nil {
		t.Fatal(err)
	}
	senderPublic := []byte(sender.Public)
	senderSignature, err := EnvelopeServerSignPeerKey(senderPublic)
	if err != nil {
		t.Fatal(err)
	}
	seed := bytes.Repeat([]byte{0x6a}, 32)
	ciphertext, err := implantCrypto.HybridEncryptToPeer(recipientPublic, recipientSignature, seed)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := implantCrypto.HybridDecryptFromPeer(senderPublic, senderSignature, ciphertext)
	if err != nil || !bytes.Equal(opened, seed) {
		t.Fatalf("hybrid peer exchange did not deliver the seed: %v", err)
	}
	if _, err := implantCrypto.HybridEncryptToPeer(recipientPublic, senderSignature, seed); err == nil {
		t.Fatal("accepted a recipient signature for a different peer")
	}
	if _, err := implantCrypto.HybridDecryptFromPeer(senderPublic, recipientSignature, ciphertext); err == nil {
		t.Fatal("accepted a sender signature for a different peer")
	}
	tampered := bytes.Clone(ciphertext)
	tampered[len(tampered)-1] ^= 1
	if _, err := implantCrypto.HybridDecryptFromPeer(senderPublic, senderSignature, tampered); err == nil {
		t.Fatal("accepted altered peer key-exchange ciphertext")
	}
}

// TestEncryptDecrypt - Test AEAD functions
func TestEncryptDecrypt(t *testing.T) {
	key := RandomSymmetricKey()
	cipher1, err := Encrypt(key, sample1)
	if err != nil {
		t.Fatal(err)
	}
	data1, err := Decrypt(key, cipher1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sample1, data1) {
		t.Fatalf("Sample does not match decrypted data")
	}

	key = RandomSymmetricKey()
	cipher2, err := Encrypt(key, sample2)
	if err != nil {
		t.Fatal(err)
	}
	data2, err := Decrypt(key, cipher2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sample2, data2) {
		t.Fatalf("Sample does not match decrypted data")
	}
}

// TestTamperData - Detect tampered ciphertext
func TestTamperData(t *testing.T) {
	key := RandomSymmetricKey()
	cipher1, err := Encrypt(key, sample1)
	if err != nil {
		t.Fatal(err)
	}

	index := insecureRand.Intn(len(cipher1))
	cipher1[index]++

	_, err = Decrypt(key, cipher1)
	if err == nil {
		t.Fatalf("Decrypted tampered data, should have resulted in Fatal")
	}
}

// TestWrongKey - Attempt to decrypt with wrong key
func TestWrongKey(t *testing.T) {
	key := RandomSymmetricKey()
	cipher1, err := Encrypt(key, sample1)
	if err != nil {
		t.Fatal(err)
	}
	key2 := RandomSymmetricKey()
	_, err = Decrypt(key2, cipher1)
	if err == nil {
		t.Fatalf("Decrypted with wrong key, should have resulted in Fatal")
	}
}

// TestCipherContext - Test CipherContext
func TestCipherContext(t *testing.T) {
	testKey := RandomSymmetricKey()
	cipherCtx1 := &CipherContext{
		Key:    testKey,
		replay: &sync.Map{},
	}
	cipherCtx2 := implantCrypto.NewCipherContext(testKey)

	sample := randomData()

	ciphertext, err := cipherCtx1.Encrypt(sample)
	if err != nil {
		t.Fatalf("Failed to encrypt sample: %s", err)
	}
	_, err = cipherCtx1.Decrypt(ciphertext[signatures.PrefixSize:])
	if err != ErrReplayAttack {
		t.Fatal("Failed to detect replay attack (1)")
	}
	_, err = cipherCtx1.Decrypt(ciphertext[signatures.PrefixSize:])
	if err != ErrReplayAttack {
		t.Fatal("Failed to detect replay attack (2)")
	}

	plaintext, err := cipherCtx2.Decrypt(ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sample, plaintext) {
		t.Fatalf("Sample does not match decrypted data")
	}
	_, err = cipherCtx2.Decrypt(ciphertext)
	if err != implantCrypto.ErrReplayAttack {
		t.Fatal("Failed to detect replay attack (3)")
	}
}

// TestEncryptDecrypt - Test AEAD functions
func TestImplantEncryptDecrypt(t *testing.T) {
	key := RandomSymmetricKey()
	cipher1, err := Encrypt(key, sample1)
	if err != nil {
		t.Fatal(err)
	}
	data1, err := implantCrypto.Decrypt(key, cipher1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sample1, data1) {
		t.Fatalf("Sample does not match decrypted data")
	}

	key = RandomSymmetricKey()
	cipher2, err := implantCrypto.Encrypt(key, sample2)
	if err != nil {
		t.Fatal(err)
	}
	data2, err := Decrypt(key, cipher2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sample2, data2) {
		t.Fatalf("Sample does not match decrypted data")
	}
}

func TestServerMinisign(t *testing.T) {
	message := randomData()
	privateKey := MinisignServerPrivateKey()
	signature := minisign.Sign(*privateKey, message)
	if !minisign.Verify(privateKey.Public().(minisign.PublicKey), message, signature) {
		t.Fatalf("Failed to very message with server minisign")
	}
	message[0]++
	if minisign.Verify(privateKey.Public().(minisign.PublicKey), message, signature) {
		t.Fatalf("Minisign verified tampered message")
	}
}

func TestImplantMinisign(t *testing.T) {
	message := randomData()
	privateKey := MinisignServerPrivateKey()
	signature := minisign.Sign(*privateKey, message)

	publicKey := privateKey.Public().(minisign.PublicKey)
	publicKeyTxt, err := publicKey.MarshalText()
	if err != nil {
		t.Fatal(err)
	}

	implantPublicKey, err := implantCrypto.DecodeMinisignPublicKey(string(publicKeyTxt))
	if err != nil {
		t.Fatal(err)
	}
	implantSig, err := implantCrypto.DecodeMinisignSignature(string(signature))
	if err != nil {
		t.Fatal(err)
	}
	valid, err := implantPublicKey.Verify(message, implantSig)
	if err != nil {
		t.Fatal(err)
	}

	if !valid {
		t.Fatal("Implant failed to verify minisign signature")
	}
	message[0]++
	valid, err = implantPublicKey.Verify(message, implantSig)
	if err == nil {
		t.Fatal("Expected invalid signature error")
	}
	if valid {
		t.Fatal("Implant verified tampered message")
	}

}
