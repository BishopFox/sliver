package c2

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"math"
	"testing"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	serverCrypto "github.com/bishopfox/sliver/server/cryptography"
	"google.golang.org/protobuf/proto"
)

type partialEnvelopeWriter struct {
	bytes.Buffer
	calls int
}

func (writer *partialEnvelopeWriter) Write(data []byte) (int, error) {
	writer.calls++
	if len(data) > 17 {
		data = data[:17]
	}
	return writer.Buffer.Write(data)
}

type stalledEnvelopeWriter struct {
	calls int
}

func (writer *stalledEnvelopeWriter) Write(data []byte) (int, error) {
	writer.calls++
	switch writer.calls {
	case 1:
		return min(17, len(data)), nil
	case 2:
		return 0, nil
	default:
		return 0, errors.New("writer retried after zero progress")
	}
}

func TestEnvelopeWritersHandlePartialAndZeroProgress(t *testing.T) {
	envelope := &sliverpb.Envelope{Type: sliverpb.MsgPing, Data: []byte("partial envelope writes")}
	payload, err := proto.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	serverPublic, err := serverCrypto.EnvelopeServerPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	serverPublicBytes, err := base64.RawStdEncoding.DecodeString(serverPublic)
	if err != nil {
		t.Fatal(err)
	}
	serverKey, err := signatures.ParsePublicKey(serverPublicBytes)
	if err != nil {
		t.Fatal(err)
	}
	implantKey, err := implantCrypto.GetEnvelopeSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, sender := range []struct {
		name  string
		role  byte
		key   *signatures.PublicKey
		write func(io.Writer) error
	}{
		{"server", signatures.RoleServer, serverKey, func(writer io.Writer) error {
			return writeSignedEnvelope(writer, envelope)
		}},
		{"implant", signatures.RoleImplant, implantKey.PublicKey(), func(writer io.Writer) error {
			return implantCrypto.WriteImplantEnvelope(writer, payload, ServerMaxMessageSize)
		}},
	} {
		t.Run(sender.name, func(t *testing.T) {
			t.Run("partial", func(t *testing.T) {
				writer := &partialEnvelopeWriter{}
				if err := sender.write(writer); err != nil {
					t.Fatal(err)
				}
				if writer.calls < 2 {
					t.Fatal("writer did not exercise partial progress")
				}
				verified, err := signatures.Verify(writer.Bytes(), sender.role, signatures.PurposeEnvelope, sender.key)
				if err != nil || !bytes.Equal(verified, payload) {
					t.Fatalf("partial writes did not produce a complete signed frame: %v", err)
				}
			})
			t.Run("zero_progress", func(t *testing.T) {
				writer := &stalledEnvelopeWriter{}
				if err := sender.write(writer); !errors.Is(err, io.ErrShortWrite) {
					t.Fatalf("zero progress returned %v, want io.ErrShortWrite", err)
				}
				if writer.calls != 2 {
					t.Fatalf("expected immediate stop after zero progress, got %d writes", writer.calls)
				}
			})
		})
	}
}

type headerOnlyEnvelopeReader struct {
	*bytes.Reader
	readsAfterHeader int
}

func (reader *headerOnlyEnvelopeReader) Read(data []byte) (int, error) {
	if reader.Len() == 0 {
		reader.readsAfterHeader++
		return 0, io.EOF
	}
	return reader.Reader.Read(data)
}

func TestServerRejectsInvalidLengthBeforeReadingSignatures(t *testing.T) {
	for _, test := range []struct {
		name   string
		length uint32
	}{
		{"zero", 0},
		{"over_limit", uint32(ServerMaxMessageSize) + 1},
		{"uint32_max", math.MaxUint32},
	} {
		t.Run(test.name, func(t *testing.T) {
			header := envelopeFrameWithDeclaredLength(test.length, nil)[:signatures.HeaderSize]
			reader := &headerOnlyEnvelopeReader{Reader: bytes.NewReader(header)}
			if _, err := readSignedEnvelope(reader); err == nil {
				t.Fatal("accepted an invalid declared envelope length")
			}
			if reader.readsAfterHeader != 0 {
				t.Fatal("read signature or payload bytes before rejecting the length")
			}
		})
	}
}

func TestServerRejectsUnknownKeyBeforeReadingPayload(t *testing.T) {
	header := envelopeFrameWithDeclaredLength(uint32(ServerMaxMessageSize), nil)[:signatures.HeaderSize]
	reader := &headerOnlyEnvelopeReader{Reader: bytes.NewReader(header)}
	if _, err := readSignedEnvelope(reader); err == nil {
		t.Fatal("accepted envelope with unknown signing key")
	}
	if reader.readsAfterHeader != 0 {
		t.Fatalf("read %d times after header before rejecting unknown signing key", reader.readsAfterHeader)
	}
}

func TestServerRejectsMismatchedPinnedIdentityBeforeReadingPayload(t *testing.T) {
	seedA := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x51}, 32))
	seedB := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x52}, 32))
	frameA, idA, keyA := newImplantSignedEnvelopeFrame(t, seedA, &sliverpb.Envelope{Type: sliverpb.MsgPing})
	frameB, idB, keyB := newImplantSignedEnvelopeFrame(t, seedB, &sliverpb.Envelope{Type: sliverpb.MsgPing})
	storeImplantSigKey(t, idA, keyA)
	storeImplantSigKey(t, idB, keyB)

	identity := &envelopeIdentity{}
	if _, err := readSignedEnvelopeForIdentity(bytes.NewReader(frameA), identity); err != nil {
		t.Fatalf("failed to pin initial identity: %v", err)
	}

	headerB := append([]byte(nil), frameB[:signatures.HeaderSize]...)
	reader := &headerOnlyEnvelopeReader{Reader: bytes.NewReader(headerB)}
	if _, err := readSignedEnvelopeForIdentity(reader, identity); err == nil {
		t.Fatal("accepted mismatched signing identity on pinned connection")
	}
	if reader.readsAfterHeader != 0 {
		t.Fatalf("read %d times after header before rejecting mismatched signing identity", reader.readsAfterHeader)
	}
}

func TestUnverifiedFrameDoesNotPinIdentity(t *testing.T) {
	seedA := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x53}, 32))
	seedB := base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0x54}, 32))
	frameA, idA, keyA := newImplantSignedEnvelopeFrame(t, seedA, &sliverpb.Envelope{Type: sliverpb.MsgPing})
	frameB, idB, keyB := newImplantSignedEnvelopeFrame(t, seedB, &sliverpb.Envelope{Type: sliverpb.MsgPing})
	storeImplantSigKey(t, idA, keyA)
	storeImplantSigKey(t, idB, keyB)

	corrupted := append([]byte(nil), frameA...)
	corrupted[signatures.HeaderSize] ^= 0xff

	identity := &envelopeIdentity{}
	if _, err := readSignedEnvelopeForIdentity(bytes.NewReader(corrupted), identity); err == nil {
		t.Fatal("accepted envelope with corrupted signature")
	}
	if _, err := readSignedEnvelopeForIdentity(bytes.NewReader(frameB), identity); err != nil {
		t.Fatalf("corrupted frame prematurely pinned identity: %v", err)
	}
}
