package c2

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"sync"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	serverCrypto "github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/protobuf/proto"
)

// envelopeIdentity pins the first authenticated sender across concurrent yamux
// streams belonging to one transport connection.
type envelopeIdentity struct {
	mu    sync.Mutex
	keyID [32]byte
	set   bool
}

func (identity *envelopeIdentity) check(keyID [32]byte) error {
	if identity == nil {
		return nil
	}
	identity.mu.Lock()
	defer identity.mu.Unlock()
	if identity.set && identity.keyID != keyID {
		return errors.New("envelope signing identity changed within connection")
	}
	return nil
}

func (identity *envelopeIdentity) accept(keyID [32]byte) error {
	if identity == nil {
		return nil
	}
	identity.mu.Lock()
	defer identity.mu.Unlock()
	if identity.set && identity.keyID != keyID {
		return errors.New("envelope signing identity changed within connection")
	}
	identity.keyID, identity.set = keyID, true
	return nil
}

// Load only public verification material. Checking the indexed record on each
// read also avoids retaining authorization after a build record is removed.
func lookupImplantSigKey(keyID [32]byte) (*signatures.PublicKey, error) {
	var build models.ImplantBuild
	if err := db.Session().Select("envelope_signing_public_key").Where("envelope_signing_key_id = ? AND envelope_signature_suite = ?", hex.EncodeToString(keyID[:]), signatures.SuiteEd25519MLDSA65).First(&build).Error; err != nil {
		return nil, errors.New("unknown implant signature key")
	}
	encoded, err := base64.RawStdEncoding.Strict().DecodeString(build.EnvelopeSigningPublicKey)
	if err != nil {
		return nil, err
	}
	key, err := signatures.ParsePublicKey(encoded)
	if err != nil {
		return nil, err
	}
	if key.ID() != keyID {
		return nil, errors.New("implant signature key ID mismatch")
	}
	return key, nil
}

func writeSignedEnvelope(w io.Writer, envelope *sliverpb.Envelope) error {
	if envelope == nil {
		return errors.New("nil envelope")
	}
	payload, err := proto.Marshal(envelope)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > ServerMaxMessageSize {
		return errors.New("invalid envelope length")
	}
	frame, err := serverCrypto.EnvelopeServerSign(payload, signatures.PurposeEnvelope)
	if err != nil {
		return err
	}
	for len(frame) > 0 {
		n, err := w.Write(frame)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(frame) {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

func readSignedEnvelope(r io.Reader) (*sliverpb.Envelope, error) {
	return readSignedEnvelopeForIdentity(r, nil)
}

func readSignedEnvelopeForIdentity(r io.Reader, identity *envelopeIdentity) (*sliverpb.Envelope, error) {
	prefix := make([]byte, signatures.PrefixSize)
	if _, err := io.ReadFull(r, prefix[:signatures.HeaderSize]); err != nil {
		return nil, err
	}
	header, err := signatures.ParseHeader(prefix[:signatures.HeaderSize], signatures.RoleImplant, signatures.PurposeEnvelope, ServerMaxMessageSize)
	if err != nil {
		return nil, err
	}
	if header.PayloadLength == 0 {
		return nil, errors.New("zero envelope length")
	}
	if err := identity.check(header.KeyID); err != nil {
		return nil, err
	}
	key, err := lookupImplantSigKey(header.KeyID)
	if err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, prefix[signatures.HeaderSize:]); err != nil {
		return nil, err
	}
	payload, err := readSocketEnvelopeData(r, int(header.PayloadLength), socketEnvelopeDiskSpoolThreshold)
	if err != nil {
		return nil, err
	}
	if err := signatures.VerifyParts(prefix, payload, signatures.RoleImplant, signatures.PurposeEnvelope, key); err != nil {
		return nil, err
	}
	if err := identity.accept(header.KeyID); err != nil {
		return nil, err
	}
	envelope := &sliverpb.Envelope{}
	if err := proto.Unmarshal(payload, envelope); err != nil {
		return nil, err
	}
	return envelope, nil
}
