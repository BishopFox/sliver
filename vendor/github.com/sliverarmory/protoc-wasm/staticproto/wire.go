package staticproto

import (
	"errors"
	"strconv"

	"github.com/sliverarmory/protoc-wasm/staticproto/wire"
)

// Errors and wire helpers used by the generated codecs.
var (
	ErrNil   = errors.New("staticproto: nil destination")
	ErrDepth = errors.New("staticproto: recursion limit exceeded")
	ErrUTF8  = errors.New("staticproto: invalid UTF-8 string")
)

func Missing(num wire.Number) error {
	return errors.New("staticproto: missing required field " + strconv.Itoa(int(num)))
}

// StartBytes writes the tag and reserves space for a length prefix.
//
//go:noinline
func StartBytes(b []byte, num wire.Number) ([]byte, int) {
	b = wire.AppendTag(b, num, wire.BytesType)
	return append(b, 0), len(b)
}

// FinishBytes fills the one-byte placeholder at start with the actual length.
// This avoids walking a nested message again to size it before every append.
func FinishBytes(b []byte, start int) []byte {
	n := uint64(len(b) - start - 1)
	if n < 128 {
		b[start] = byte(n)
		return b
	}
	width := wire.SizeVarint(n)
	b = append(b, make([]byte, width-1)...)
	copy(b[start+width:], b[start+1:])
	wire.AppendVarint(b[:start], n)
	return b
}

// Decoder reads one field at a time. Raw and Bytes alias the input until
// consumed. Generated code copies all bytes it retains, including unknowns.
type Decoder struct {
	Rest   []byte
	Raw    []byte
	Number wire.Number
	Type   wire.Type
	Bits   uint64
	Bytes  []byte
	Err    error
}

func (d *Decoder) Next() bool {
	if len(d.Rest) == 0 || d.Err != nil {
		return false
	}
	num, typ, n := wire.ConsumeTag(d.Rest)
	if n < 0 {
		d.Err = wire.ParseError(n)
		return false
	}
	if !num.IsValid() {
		d.Err = errors.New("staticproto: invalid field number")
		return false
	}
	d.Number, d.Type = num, typ
	b := d.Rest[n:]
	var k int
	switch typ {
	case wire.VarintType:
		d.Bits, k = wire.ConsumeVarint(b)
	case wire.Fixed32Type:
		var v uint32
		v, k = wire.ConsumeFixed32(b)
		d.Bits = uint64(v)
	case wire.Fixed64Type:
		d.Bits, k = wire.ConsumeFixed64(b)
	case wire.BytesType:
		d.Bytes, k = wire.ConsumeBytes(b)
	case wire.StartGroupType:
		d.Bytes, k = wire.ConsumeGroup(num, b)
	default:
		d.Err = errors.New("staticproto: invalid wire type or unexpected end group")
		return false
	}
	if k < 0 {
		d.Err = wire.ParseError(k)
		return false
	}
	d.Raw, d.Rest = d.Rest[:n+k], b[k:]
	return true
}

// Keep slice growth here, out of the generated code for each field.
// Field zero denotes an untagged item inside a packed field.
//
//go:noinline
func AppendUnknown(b, raw []byte) []byte {
	return append(b, raw...)
}

//go:noinline
func AppendVarint(b []byte, num wire.Number, v uint64) []byte {
	if num != 0 {
		b = wire.AppendTag(b, num, wire.VarintType)
	}
	return wire.AppendVarint(b, v)
}

//go:noinline
func AppendFixed32(b []byte, num wire.Number, v uint32) []byte {
	if num != 0 {
		b = wire.AppendTag(b, num, wire.Fixed32Type)
	}
	return wire.AppendFixed32(b, v)
}

//go:noinline
func AppendFixed64(b []byte, num wire.Number, v uint64) []byte {
	if num != 0 {
		b = wire.AppendTag(b, num, wire.Fixed64Type)
	}
	return wire.AppendFixed64(b, v)
}

//go:noinline
func AppendBytes(b []byte, num wire.Number, v []byte) []byte {
	if num != 0 {
		b = wire.AppendTag(b, num, wire.BytesType)
	}
	return wire.AppendBytes(b, v)
}

//go:noinline
func AppendString(b []byte, num wire.Number, v string) []byte {
	if num != 0 {
		b = wire.AppendTag(b, num, wire.BytesType)
	}
	return wire.AppendString(b, v)
}

// AppendScalars accepts either a packed list or a single unpacked value.
// The generated caller has already checked for the two allowed wire types.
func AppendScalars[T any](dst []T, d *Decoder, typ wire.Type, convert func(uint64) T) []T {
	if d.Type == typ {
		return append(dst, convert(d.Bits))
	}
	for b := d.Bytes; len(b) > 0; {
		var bits uint64
		var n int
		switch typ {
		case wire.Fixed32Type:
			var v uint32
			v, n = wire.ConsumeFixed32(b)
			bits = uint64(v)
		case wire.Fixed64Type:
			bits, n = wire.ConsumeFixed64(b)
		default:
			bits, n = wire.ConsumeVarint(b)
		}
		if n < 0 {
			d.Err = wire.ParseError(n)
			break
		}
		dst = append(dst, convert(bits))
		b = b[n:]
	}
	return dst
}
