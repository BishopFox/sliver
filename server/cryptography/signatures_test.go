package cryptography

import (
	"bytes"
	"encoding/base64"
	"sync"
	"testing"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
)

func TestEnvelopeServerKeyPersistence(t *testing.T) {
	first, err := EnvelopeServerPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	envelopeServerKeyMu.Lock()
	envelopeServerKey = nil
	envelopeServerKeyMu.Unlock()
	const workers = 12
	var wait sync.WaitGroup
	for range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			key, err := EnvelopeServerPrivateKey()
			if err != nil {
				t.Error(err)
				return
			}
			if key.PublicKey().ID() != first.PublicKey().ID() {
				t.Error("reloading changed the persisted server identity")
			}
		}()
	}
	wait.Wait()
}

func TestSignedCiphertextPurposeAndReplay(t *testing.T) {
	key := RandomSymmetricKey()
	server := NewCipherContext(key)
	implant := implantCrypto.NewCipherContext(key)
	message := []byte("signed encrypted protobuf envelope")
	frame, err := server.Encrypt(message)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := implant.DecryptBootstrap(frame); err == nil {
		t.Fatal("accepted traffic ciphertext as a bootstrap response")
	}
	plain, err := implant.Decrypt(frame)
	if err != nil || !bytes.Equal(message, plain) {
		t.Fatalf("traffic round trip failed: %v", err)
	}
	if _, err := implant.Decrypt(frame); err != implantCrypto.ErrReplayAttack {
		t.Fatalf("replayed ciphertext returned %v", err)
	}
	bootstrap, err := server.EncryptBootstrap(message)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := implant.Decrypt(bootstrap); err == nil {
		t.Fatal("accepted a bootstrap response as ordinary traffic")
	}
	plain, err = implant.DecryptBootstrap(bootstrap)
	if err != nil || !bytes.Equal(message, plain) {
		t.Fatalf("bootstrap round trip failed: %v", err)
	}
	for _, index := range []int{signatures.HeaderSize, signatures.HeaderSize + 64, signatures.PrefixSize} {
		changed := bytes.Clone(frame)
		changed[index] ^= 1
		if _, err := implantCrypto.NewCipherContext(key).Decrypt(changed); err == nil {
			t.Fatalf("accepted corrupted ciphertext frame at offset %d", index)
		}
	}
}

func TestPeerKeyCertificatePurpose(t *testing.T) {
	public := []byte(implantPeerHybridKeyPair.Public)
	certificate, err := EnvelopeServerSignPeerKey(public)
	if err != nil {
		t.Fatal(err)
	}
	if !implantCrypto.VerifyPeerKey(public, certificate) {
		t.Fatal("rejected a peer key certificate")
	}
	if implantCrypto.VerifyPeerKey(append(bytes.Clone(public), 'x'), certificate) {
		t.Fatal("accepted a certificate for a different peer key")
	}
	otherPurpose, err := EnvelopeServerSign(public, signatures.PurposeEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if implantCrypto.VerifyPeerKey(public, base64.RawStdEncoding.EncodeToString(otherPurpose)) {
		t.Fatal("accepted an envelope signature as a peer key certificate")
	}
	if implantCrypto.VerifyPeerKey(public, MinisignServerSign(public)) {
		t.Fatal("accepted a legacy classical-only certificate")
	}
}
