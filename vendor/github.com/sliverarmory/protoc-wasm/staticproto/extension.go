package staticproto

import (
	"cmp"
	"slices"

	"github.com/sliverarmory/protoc-wasm/staticproto/wire"
)

// Extension represents a generated, statically typed extension key. Extension
// data lives in the unknown-field buffer so that readers without the key can
// always forward the original wire data.
type Extension[M Message, V any] struct {
	Number   wire.Number
	WireType wire.Type
	Packable bool
	Encode   func(V, MarshalOptions) ([]byte, error)
	Decode   func([]byte, UnmarshalOptions) (V, error)
	Equal    func(V, V) bool
}

func (key *Extension[M, V]) matches(d *Decoder) bool {
	return d.Number == key.Number && (d.Type == key.WireType || key.Packable && d.Type == wire.BytesType)
}

func HasExtension[M Message, V any](m M, key *Extension[M, V]) bool {
	d := Decoder{Rest: m.ProtoUnknown()}
	for d.Next() {
		if key.matches(&d) {
			return true
		}
	}
	return false
}

// GetExtension returns a snapshot, including partially initialized messages.
// It returns the default for missing or malformed data. Use ReadExtension
// to validate required fields and SetExtension to persist edits.
func GetExtension[M Message, V any](m M, key *Extension[M, V]) V {
	// A caller that chose AllowPartial must still be able to inspect
	// the fields that were present. ReadExtension remains strict.
	v, err := key.Decode(m.ProtoUnknown(), UnmarshalOptions{RecursionLimit: RecursionLimit, AllowPartial: true})
	if err != nil {
		v, _ = key.Decode(nil, UnmarshalOptions{RecursionLimit: RecursionLimit})
	}
	return v
}

// ReadExtension validates the extension payload on demand.
func ReadExtension[M Message, V any](m M, key *Extension[M, V]) (V, error) {
	return key.Decode(m.ProtoUnknown(), UnmarshalOptions{RecursionLimit: RecursionLimit})
}

func SetExtension[M Message, V any](m M, key *Extension[M, V], v V) error {
	b, err := key.Encode(v, MarshalOptions{AllowPartial: true})
	if err != nil {
		return err
	}
	return replaceExtension(m, key, b)
}

func ClearExtension[M Message, V any](m M, key *Extension[M, V]) error {
	return replaceExtension(m, key, nil)
}

func replaceExtension[M Message, V any](m M, key *Extension[M, V], b []byte) error {
	if !m.ProtoValid() {
		return ErrNil
	}
	d := Decoder{Rest: m.ProtoUnknown()}
	var out []byte
	for d.Next() {
		if !key.matches(&d) {
			out = append(out, d.Raw...)
		}
	}
	if d.Err != nil {
		return d.Err
	}
	m.ProtoSetUnknown(append(out, b...))
	return nil
}

// ExtensionType is implemented by typed keys. No global registry is used.
type ExtensionType interface {
	FieldNumber() wire.Number
	matches(*Decoder) bool
	applies(Message) bool
	decode([]byte, UnmarshalOptions) (any, error)
	encode(any, MarshalOptions) ([]byte, error)
	equal(any, any) bool
}

func (key *Extension[M, V]) FieldNumber() wire.Number { return key.Number }
func (key *Extension[M, V]) applies(m Message) bool   { _, ok := m.(M); return ok }
func (key *Extension[M, V]) decode(b []byte, o UnmarshalOptions) (any, error) {
	return key.Decode(b, o)
}
func (key *Extension[M, V]) encode(v any, o MarshalOptions) ([]byte, error) {
	return key.Encode(v.(V), o)
}
func (key *Extension[M, V]) equal(a, b any) bool { return key.Equal(a.(V), b.(V)) }

type extendable interface {
	Message
	ProtoExtensions() []ExtensionType
}

func keysFor(m Message, extra []ExtensionType) []ExtensionType {
	var keys []ExtensionType
	if x, ok := m.(extendable); ok {
		keys = x.ProtoExtensions()
	}
	if len(extra) == 0 {
		return keys
	}
	for _, key := range extra {
		if key.applies(m) {
			keys = append(keys, key)
		}
	}
	slices.SortStableFunc(keys, func(a, b ExtensionType) int { return cmp.Compare(a.FieldNumber(), b.FieldNumber()) })
	return slices.CompactFunc(keys, func(a, b ExtensionType) bool { return a.FieldNumber() == b.FieldNumber() })
}

// KeepExtension implements DiscardUnknown for an extendable message. Decode
// and re-encode only the incoming occurrence so unknowns inside an extension
// are dropped without changing any data already present during a merge.
// Required fields are checked after all occurrences have been combined.
func (o UnmarshalOptions) KeepExtension(m Message, d *Decoder) error {
	for _, key := range keysFor(m, o.Extensions) {
		if !key.matches(d) {
			continue
		}
		o.AllowPartial = true
		o.RecursionLimit++
		value, err := key.decode(d.Raw, o)
		if err != nil {
			return err
		}
		b, err := key.encode(value, MarshalOptions{AllowPartial: true, Extensions: o.Extensions})
		if err != nil {
			return err
		}
		m.ProtoSetUnknown(append(m.ProtoUnknown(), b...))
		break
	}
	return nil
}

// Split the original wire bytes by typed key. Each key sees all of its
// occurrences together, allowing singular submessages to merge first.
func splitExtensions(m Message, keys []ExtensionType) ([][]byte, []byte, error) {
	raw := m.ProtoUnknown()
	if len(keys) == 0 || len(raw) == 0 {
		return nil, raw, nil
	}
	fields := make([][]byte, len(keys))
	var unknown []byte
	d := Decoder{Rest: raw}
next:
	for d.Next() {
		for i, key := range keys {
			if key.matches(&d) {
				fields[i] = append(fields[i], d.Raw...)
				continue next
			}
		}
		unknown = append(unknown, d.Raw...)
	}
	return fields, unknown, d.Err
}

// RangeExtensions visits populated keys in field-number order. Pass keys
// declared outside the message package after the callback. Values are copies.
func RangeExtensions(m Message, visit func(ExtensionType, any) bool, extra ...ExtensionType) error {
	return (UnmarshalOptions{RecursionLimit: RecursionLimit, Extensions: extra, AllowPartial: true}).rangeExtensions(m, visit)
}
func (o UnmarshalOptions) rangeExtensions(m Message, visit func(ExtensionType, any) bool) error {
	if len(m.ProtoUnknown()) == 0 {
		return nil
	}
	keys := keysFor(m, o.Extensions)
	fields, _, err := splitExtensions(m, keys)
	if err != nil {
		return err
	}
	for i, b := range fields {
		if len(b) == 0 {
			continue
		}
		v, err := keys[i].decode(b, o)
		if err != nil {
			return err
		}
		if !visit(keys[i], v) {
			break
		}
	}
	return nil
}

// CheckExtensions validates complete extension payloads at the parent
// message's depth. A generated single-field wrapper consumes that depth.
func (o UnmarshalOptions) CheckExtensions(m Message) error {
	if len(m.ProtoUnknown()) == 0 {
		return nil
	}
	return o.rangeExtensions(m, func(ExtensionType, any) bool { return true })
}

// ExtensionSize counts extensions and unknowns. Deterministic output merges
// singular occurrences and may change the packing of repeated fields.
func (o MarshalOptions) ExtensionSize(m Message) int {
	n := len(m.ProtoUnknown())
	if !o.Deterministic || n == 0 {
		return n
	}
	o.AllowPartial = true
	fields, unknown, err := o.AppendExtensions(nil, m)
	if err != nil {
		return n
	}
	return len(fields) + len(unknown)
}

// AppendExtensions emits known extensions before ordinary fields and returns
// the remaining unknown fields to be appended after the message.
func (o MarshalOptions) AppendExtensions(b []byte, m Message) ([]byte, []byte, error) {
	if len(m.ProtoUnknown()) == 0 {
		return b, nil, nil
	}
	keys := keysFor(m, o.Extensions)
	fields, unknown, err := splitExtensions(m, keys)
	if err != nil {
		return b, nil, err
	}
	dec := UnmarshalOptions{AllowPartial: o.AllowPartial, RecursionLimit: RecursionLimit, Extensions: o.Extensions}
	for i, raw := range fields {
		if len(raw) == 0 {
			continue
		}
		v, err := keys[i].decode(raw, dec)
		if err != nil {
			return b, nil, err
		}
		if o.Deterministic {
			raw, err = keys[i].encode(v, o)
			if err != nil {
				return b, nil, err
			}
		}
		b = append(b, raw...)
	}
	return b, unknown, nil
}

// EqualExtensions compares typed contents (including merged and packed
// values) separately from unrecognized fields.
func EqualExtensions(x, y Message) bool {
	if len(x.ProtoUnknown()) == 0 && len(y.ProtoUnknown()) == 0 {
		return true
	}
	keys := keysFor(x, nil)
	a, u, err := splitExtensions(x, keys)
	b, v, other := splitExtensions(y, keys)
	if err != nil || other != nil || !EqualUnknown(u, v) || len(a) != len(b) {
		return false
	}
	o := UnmarshalOptions{AllowPartial: true, RecursionLimit: RecursionLimit}
	for i, k := range keys {
		if len(a) == 0 {
			break
		}
		if (len(a[i]) == 0) != (len(b[i]) == 0) {
			return false
		}
		if len(a[i]) == 0 {
			continue
		}
		first, err := k.decode(a[i], o)
		second, other := k.decode(b[i], o)
		if err != nil || other != nil || !k.equal(first, second) {
			return false
		}
	}
	return true
}
