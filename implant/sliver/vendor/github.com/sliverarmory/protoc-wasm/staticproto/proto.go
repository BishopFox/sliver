// Package staticproto provides binary protobuf operations for messages generated
// with --go_opt=mode=static. It does not register types or use descriptors.
package staticproto

import (
	"errors"
	"io"

	"github.com/sliverarmory/protoc-wasm/staticproto/wire"
)

// Message is implemented by pointers to static messages. Only codec hooks and
// the upstream-compatible Reset method are required; convenience methods may
// be omitted when their names collide with schema fields or getters.
type Message interface {
	ProtoNew() Message
	ProtoValid() bool
	ProtoEqual(Message) bool
	ProtoMerge(Message)
	ProtoSize(MarshalOptions) int
	ProtoMarshal([]byte, MarshalOptions) ([]byte, error)
	ProtoUnmarshal([]byte, UnmarshalOptions) error
	ProtoCheck(UnmarshalOptions) error
	Reset()
	ProtoUnknown() []byte
	ProtoSetUnknown([]byte)
}

// MarshalOptions controls wire output. Extensions supplies additional
// keys declared outside the message package.
type MarshalOptions struct {
	Deterministic bool
	AllowPartial  bool
	Extensions    []ExtensionType
}

// UnmarshalOptions controls parsing. Zero selects the default recursion
// limit. MaxSize applies only to UnmarshalFrom. Zero selects 4 MiB and -1
// removes the frame cap. Additional extension keys are scoped to this call.
type UnmarshalOptions struct {
	Merge          bool
	AllowPartial   bool
	DiscardUnknown bool
	RecursionLimit int
	MaxSize        int64
	Extensions     []ExtensionType
}

// Child propagates the caller's options one message level down.
func (o UnmarshalOptions) Child() UnmarshalOptions {
	o.RecursionLimit--
	return o
}

// MessageName reports an optional caller-provided name. Generated types
// contain no names. Applications can define StaticName on their own types.
func MessageName(m Message) string {
	if named, ok := m.(interface{ StaticName() string }); ok {
		return named.StaticName()
	}
	return ""
}

func Reset(m Message) { m.Reset() }
func CheckInitialized(m Message) error {
	if m == nil {
		return nil
	}
	return m.ProtoCheck(UnmarshalOptions{RecursionLimit: RecursionLimit})
}

func Size(m Message) int { return MarshalOptions{}.Size(m) }
func (o MarshalOptions) Size(m Message) int {
	if m == nil {
		return 0
	}
	return m.ProtoSize(o)
}

func Marshal(m Message) ([]byte, error) { return MarshalOptions{}.Marshal(m) }
func (o MarshalOptions) Marshal(m Message) ([]byte, error) {
	if m == nil {
		return nil, nil
	}
	return m.ProtoMarshal(make([]byte, 0, m.ProtoSize(o)), o)
}

func MarshalAppend(dst []byte, m Message) ([]byte, error) {
	return MarshalOptions{}.MarshalAppend(dst, m)
}
func (o MarshalOptions) MarshalAppend(dst []byte, m Message) ([]byte, error) {
	if m == nil {
		return dst, nil
	}
	return m.ProtoMarshal(dst, o)
}

func Unmarshal(b []byte, m Message) error { return UnmarshalOptions{}.Unmarshal(b, m) }
func (o UnmarshalOptions) Unmarshal(b []byte, m Message) error {
	if m == nil || !m.ProtoValid() {
		return ErrNil
	}
	if o.RecursionLimit == 0 {
		o.RecursionLimit = RecursionLimit
	}
	if !o.Merge {
		m.Reset()
	}
	if err := m.ProtoUnmarshal(b, o); err != nil {
		return err
	}
	return m.ProtoCheck(o)
}

func Ptr[T any](v T) *T          { return &v }
func Bool(v bool) *bool          { return &v }
func String(v string) *string    { return &v }
func Int32(v int32) *int32       { return &v }
func Int64(v int64) *int64       { return &v }
func Uint32(v uint32) *uint32    { return &v }
func Uint64(v uint64) *uint64    { return &v }
func Float32(v float32) *float32 { return &v }
func Float64(v float64) *float64 { return &v }

// MarshalTo writes a varint length followed by the message, like protodelim.MarshalTo.
func MarshalTo(w io.Writer, m Message) (int, error) { return MarshalOptions{}.MarshalTo(w, m) }
func (o MarshalOptions) MarshalTo(w io.Writer, m Message) (int, error) {
	b, err := o.Marshal(m)
	if err != nil {
		return 0, err
	}
	prefix := wire.AppendVarint(nil, uint64(len(b)))
	written, err := w.Write(prefix)
	if err != nil {
		return written, err
	}
	if written != len(prefix) {
		return written, io.ErrShortWrite
	}
	k, err := w.Write(b)
	if err == nil && k != len(b) {
		err = io.ErrShortWrite
	}
	return written + k, err
}

// Reader supports both the frame prefix and the message body.
type Reader interface {
	io.Reader
	io.ByteReader
}

var ErrFrameSize = errors.New("staticproto: frame exceeds size limit")

// UnmarshalFrom reads one varint-delimited message with a 4 MiB limit.
func UnmarshalFrom(r Reader, m Message) error { return UnmarshalOptions{}.UnmarshalFrom(r, m) }
func (o UnmarshalOptions) UnmarshalFrom(r Reader, m Message) error {
	n, err := wire.ReadVarint(r)
	if err != nil {
		return err
	}
	limit := o.MaxSize
	if limit == 0 {
		limit = 4 << 20
	}
	if limit < -1 || n > uint64(^uint(0)>>1) || (limit >= 0 && n > uint64(limit)) {
		return ErrFrameSize
	}
	b := make([]byte, int(n))
	if _, err := io.ReadFull(r, b); err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	return o.Unmarshal(b, m)
}

// Preserve the default recursion bound used by wire.
const RecursionLimit = wire.DefaultRecursionLimit
