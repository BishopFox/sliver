// Package wire implements the protobuf wire primitives used by static codecs.
// Consume functions return the number of bytes read or a negative code for
// ParseError. Slices returned by these functions alias the input.
package wire

import (
	"errors"
	"io"
	"math/bits"
)

type Number int32
type Type int8

const (
	MinValidNumber        Number = 1
	MaxValidNumber        Number = 1<<29 - 1
	DefaultRecursionLimit        = 10000

	VarintType     Type = 0
	Fixed64Type    Type = 1
	BytesType      Type = 2
	StartGroupType Type = 3
	EndGroupType   Type = 4
	Fixed32Type    Type = 5
)

func (n Number) IsValid() bool { return n >= MinValidNumber && n <= MaxValidNumber }

// Keep the same negative lengths as protowire.
const (
	truncated = -1
	badNumber = -2
	overflow  = -3
	badType   = -4
	badEnd    = -5
	tooDeep   = -6
)

func ParseError(n int) error {
	if n >= 0 {
		return nil
	}
	switch n {
	case truncated:
		return io.ErrUnexpectedEOF
	case badNumber:
		return errors.New("proto: invalid field number")
	case overflow:
		return errors.New("proto: variable length integer overflow")
	case badType:
		return errors.New("proto: cannot parse reserved wire type")
	case badEnd:
		return errors.New("proto: mismatching end group marker")
	default:
		return errors.New("proto: parse error")
	}
}

func SizeVarint(v uint64) int { return (bits.Len64(v|1) + 6) / 7 }
func SizeBytes(n int) int     { return SizeVarint(uint64(n)) + n }

func EncodeBool(v bool) uint64 {
	if v {
		return 1
	}
	return 0
}

func EncodeZigZag(v int64) uint64 { return uint64(v<<1 ^ v>>63) }
func DecodeZigZag(v uint64) int64 { return int64(v>>1) ^ -int64(v&1) }

func AppendTag(b []byte, num Number, typ Type) []byte {
	return AppendVarint(b, uint64(num)<<3|uint64(typ))
}

func ConsumeTag(b []byte) (Number, Type, int) {
	tag, n := ConsumeVarint(b)
	if n < 0 {
		return 0, 0, n
	}
	// Tag decoding accepts positive numbers representable by Number.
	// Message decoders apply the narrower schema limit with IsValid.
	num := tag >> 3
	if num == 0 || num > 1<<31-1 {
		return 0, 0, badNumber
	}
	return Number(num), Type(tag & 7), n
}

func AppendVarint(b []byte, v uint64) []byte {
	for v >= 128 {
		b = append(b, byte(v)|128)
		v >>= 7
	}
	return append(b, byte(v))
}

func ConsumeVarint(b []byte) (uint64, int) {
	var v uint64
	for i, c := range b {
		// Nine bytes hold 63 bits. The tenth byte must finish the value.
		if i == 9 && c > 1 {
			return 0, overflow
		}
		v |= uint64(c&127) << (7 * i)
		if c < 128 {
			return v, i + 1
		}
	}
	return 0, truncated
}

// ReadVarint reads a frame length without consuming any of the body.
// A clean EOF is distinct from an incomplete length prefix.
func ReadVarint(r io.ByteReader) (uint64, error) {
	var v uint64
	for shift := 0; shift <= 63; shift += 7 {
		c, err := r.ReadByte()
		if err != nil {
			if err == io.EOF && shift != 0 {
				err = io.ErrUnexpectedEOF
			}
			return v, err
		}
		if c < 128 {
			if shift == 63 && c > 1 {
				break
			}
			return v | uint64(c)<<shift, nil
		}
		v |= uint64(c&127) << shift
	}
	return v, errors.New("binary: varint overflows a 64-bit integer")
}

func AppendFixed32(b []byte, v uint32) []byte {
	return append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

func AppendFixed64(b []byte, v uint64) []byte {
	return AppendFixed32(AppendFixed32(b, uint32(v)), uint32(v>>32))
}

func little32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func ConsumeFixed32(b []byte) (uint32, int) {
	if len(b) < 4 {
		return 0, truncated
	}
	return little32(b), 4
}

func ConsumeFixed64(b []byte) (uint64, int) {
	if len(b) < 8 {
		return 0, truncated
	}
	return uint64(little32(b)) | uint64(little32(b[4:]))<<32, 8
}

func AppendBytes(b []byte, v []byte) []byte {
	return append(AppendVarint(b, uint64(len(v))), v...)
}

func AppendString(b []byte, v string) []byte {
	return append(AppendVarint(b, uint64(len(v))), v...)
}

func ConsumeBytes(b []byte) ([]byte, int) {
	size, n := ConsumeVarint(b)
	if n < 0 {
		return nil, n
	}
	if size > uint64(len(b)-n) {
		return nil, truncated
	}
	end := n + int(size)
	return b[n:end], end
}

func scalarSize(typ Type, b []byte) (n int) {
	switch typ {
	case VarintType:
		_, n = ConsumeVarint(b)
	case BytesType:
		_, n = ConsumeBytes(b)
	case Fixed32Type:
		_, n = ConsumeFixed32(b)
	case Fixed64Type:
		_, n = ConsumeFixed64(b)
	case EndGroupType:
		return badEnd
	default:
		return badType
	}
	return n
}

// ConsumeGroup scans the group's contents, including nested groups. The
// returned length includes the entire end tag, even if it is overlong.
func ConsumeGroup(num Number, b []byte) ([]byte, int) {
	// Use an explicit stack so deeply nested input cannot grow the call stack.
	groups := []Number{num}
	for pos := 0; ; {
		field, typ, n := ConsumeTag(b[pos:])
		if n < 0 {
			return nil, n
		}
		switch typ {
		case StartGroupType:
			if len(groups) > DefaultRecursionLimit {
				return nil, tooDeep
			}
			groups = append(groups, field)
		case EndGroupType:
			last := len(groups) - 1
			if field != groups[last] {
				return nil, badEnd
			}
			if last == 0 {
				return b[:pos], pos + n
			}
			groups = groups[:last]
		default:
			size := scalarSize(typ, b[pos+n:])
			if size < 0 {
				return nil, size
			}
			pos += size
		}
		pos += n
	}
}

func ConsumeField(b []byte) (Number, Type, int) {
	num, typ, n := ConsumeTag(b)
	if n < 0 {
		return 0, 0, n
	}
	var size int
	if typ == StartGroupType {
		_, size = ConsumeGroup(num, b[n:])
	} else {
		size = scalarSize(typ, b[n:])
	}
	if size < 0 {
		return 0, 0, size
	}
	return num, typ, n + size
}
