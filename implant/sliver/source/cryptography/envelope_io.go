package cryptography

import (
	"errors"
	"io"
	"math"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
)

var ErrEnvelopeTooLarge = errors.New("envelope exceeds maximum length")

// ReadServerEnvelope authenticates the exact bytes before protobuf decoding.
func ReadServerEnvelope(r io.Reader, max uint32) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil envelope reader")
	}
	prefix := make([]byte, signatures.PrefixSize)
	if _, err := io.ReadFull(r, prefix[:signatures.HeaderSize]); err != nil {
		return nil, err
	}
	header, err := signatures.ParseHeader(prefix[:signatures.HeaderSize], signatures.RoleServer, signatures.PurposeEnvelope, math.MaxUint32)
	if err != nil {
		return nil, err
	}
	if header.PayloadLength > max {
		return nil, ErrEnvelopeTooLarge
	}
	if header.PayloadLength == 0 {
		return nil, errors.New("zero envelope length")
	}
	if _, err := io.ReadFull(r, prefix[signatures.HeaderSize:]); err != nil {
		return nil, err
	}
	payload := make([]byte, int(header.PayloadLength))
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	if err := VerifyServerEnvelope(prefix, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// WriteImplantEnvelope writes a complete authenticated record, including when
// the stream writer makes partial progress.
func WriteImplantEnvelope(w io.Writer, payload []byte, max uint32) error {
	if w == nil {
		return errors.New("nil envelope writer")
	}
	if uint64(len(payload)) > uint64(max) {
		return ErrEnvelopeTooLarge
	}
	if len(payload) == 0 {
		return errors.New("zero envelope length")
	}
	frame, err := SignEnvelope(payload)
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
