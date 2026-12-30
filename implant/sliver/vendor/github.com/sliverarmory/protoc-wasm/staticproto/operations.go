package staticproto

import (
	"bytes"
	"math"

	"github.com/sliverarmory/protoc-wasm/staticproto/wire"
)

// Equal compares message types, presence, values and unknown fields.
func Equal(x, y Message) bool {
	if x == nil || y == nil {
		return x == nil && y == nil
	}
	return x.ProtoEqual(y)
}

// Clone returns an independent copy of m, preserving nil and typed nil.
func Clone(m Message) Message { return CloneOf(m) }

// CloneOf returns a deep copy with the same static type as m.
func CloneOf[M Message](m M) M {
	if any(m) == nil || !m.ProtoValid() {
		return m
	}
	dst := m.ProtoNew().(M)
	dst.ProtoMerge(m)
	return dst
}

// Merge copies populated fields from src into dst. Singular messages merge,
// repeated fields append and map entries replace by key. Merge panics when
// dst is invalid or the concrete types differ.
func Merge(dst, src Message) {
	dst.ProtoMerge(src)
}

// EqualElement compares messages whose presence is already established by
// their list index, map key or oneof case. Nil then means an empty message.
func EqualElement(x, y Message) bool {
	if !x.ProtoValid() {
		x = x.ProtoNew()
	}
	if !y.ProtoValid() {
		y = y.ProtoNew()
	}
	return x.ProtoEqual(y)
}

// EqualFloat treats all NaNs as equal. Only fields with implicit presence
// distinguish zero (absent) from negative zero (present).
func EqualFloat(x, y float64, implicit bool) bool {
	if x == y {
		return !implicit || x != 0 || math.Signbit(x) == math.Signbit(y)
	}
	return math.IsNaN(x) && math.IsNaN(y)
}

// EqualUnknown compares raw occurrences in order within each field number.
// Interleaving between different numbers does not affect equality.
func EqualUnknown(x, y []byte) bool {
	if len(x) != len(y) {
		return false
	}
	if bytes.Equal(x, y) {
		return true
	}
	byNumber := make(map[wire.Number][]byte)
	for len(x) > 0 {
		num, _, n := wire.ConsumeField(x)
		if n < 0 {
			return false
		}
		byNumber[num] = append(byNumber[num], x[:n]...)
		x = x[n:]
	}
	// Consume the matching bytes from each group. The equal total lengths
	// guarantee there are no leftovers once all fields in y have matched.
	for len(y) > 0 {
		num, _, n := wire.ConsumeField(y)
		if n < 0 || !bytes.HasPrefix(byNumber[num], y[:n]) {
			return false
		}
		byNumber[num] = byNumber[num][n:]
		y = y[n:]
	}
	return true
}
