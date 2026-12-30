package internal_static

import (
	"slices"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/internal/order"
	"google.golang.org/protobuf/internal/strs"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func wireType(f *protogen.Field) protowire.Type {
	switch f.Desc.Kind() {
	case protoreflect.Fixed32Kind, protoreflect.Sfixed32Kind, protoreflect.FloatKind:
		return protowire.Fixed32Type
	case protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind, protoreflect.DoubleKind:
		return protowire.Fixed64Type
	case protoreflect.MessageKind, protoreflect.BytesKind, protoreflect.StringKind:
		return protowire.BytesType
	case protoreflect.GroupKind:
		return protowire.StartGroupType
	default:
		return protowire.VarintType
	}
}

// Size and MarshalAppend share the same traversal and presence checks.
func (c codec) marshal(m *protogen.Message) {
	name := m.GoIdent.GoName
	c.P("func (x *", name, ") Marshal() ([]byte,error) { return ", c.rt("Marshal"), "(x) }")
	c.P("func (x *", name, ") Size() int {return x.ProtoSize(", c.rt("MarshalOptions"), "{})}")
	c.P("func (x *", name, ") ProtoSize(o ", c.rt("MarshalOptions"), ") int {")
	c.P("if x == nil { return 0 }")
	if extendable(m) {
		c.P("n := o.ExtensionSize(x)")
	} else {
		c.P("n := len(x.unknownFields)")
	}
	w := writer{codec: c, sizing: true}
	for _, f := range m.Fields {
		w.field(f)
	}
	c.P("return n")
	c.P("}")
	c.P("func (x *", name, ") MarshalAppend(b []byte)([]byte,error){return x.ProtoMarshal(b,", c.rt("MarshalOptions"), "{})}")
	c.P("func (x *", name, ") ProtoMarshal(b []byte,o ", c.rt("MarshalOptions"), ")([]byte,error){")
	c.checkNil(m, "b,")
	unknown := "x.unknownFields"
	if extendable(m) {
		c.P("b,raw,err:=o.AppendExtensions(b,x);if err!=nil{return b,err}")
		unknown = "raw"
	}
	w.sizing = false
	// Match upstream's extension, ordinary field, real oneof, unknown order.
	fields := slices.Clone(m.Fields)
	slices.SortFunc(fields, func(a, b *protogen.Field) int {
		if order.LegacyFieldOrder(a.Desc, b.Desc) {
			return -1
		}
		if order.LegacyFieldOrder(b.Desc, a.Desc) {
			return 1
		}
		return 0
	})
	for _, f := range fields {
		if f.Desc.Cardinality() == protoreflect.Required {
			c.P("if !o.AllowPartial && x.", storage(f), "==nil{return b,", c.rt("Missing"), "(", f.Desc.Number(), ")}")
		}
		w.field(f)
	}
	c.P("return ", c.rt("AppendUnknown"), "(b,", unknown, "),nil")
	c.P("}")
}

// A nil element in a repeated field or map encodes as an empty message.
// That representation is only valid if the message has no required fields.
func (c codec) checkNil(m *protogen.Message, prefix string) {
	for _, f := range m.Fields {
		if f.Desc.Cardinality() == protoreflect.Required {
			c.P("if x==nil && !o.AllowPartial {return ", prefix, c.rt("Missing"), "(", f.Desc.Number(), ")}")
			break
		}
	}
	c.P("if x==nil {return ", prefix, "nil}")
}

type writer struct {
	codec
	sizing bool
}

func (w writer) present(f *protogen.Field, v string) string {
	if f.Desc.HasPresence() || f.Message != nil {
		return v + " != nil"
	}
	switch f.Desc.Kind() {
	case protoreflect.StringKind, protoreflect.BytesKind:
		return "len(" + v + ") != 0"
	case protoreflect.BoolKind:
		return v
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return v + " != 0 || " + w.math("Signbit") + "(float64(" + v + "))"
	default:
		return v + " != 0"
	}
}

func (w writer) field(f *protogen.Field) {
	v := "x." + storage(f)
	switch {
	case f.Desc.IsMap():
		key, val := f.Message.Fields[0], f.Message.Fields[1]
		switch {
		case w.sizing:
			w.P("for k,v := range ", v, " {")
		case key.Desc.Kind() == protoreflect.BoolKind:
			w.P("for k,v:=range ", w.rt("BoolEntries"), "(", v, "){")
		default:
			w.P("for k,v:=range ", w.rt("Entries"), "(", v, ",o.Deterministic){")
		}
		w.delimited(f, func() {
			w.single(key, "k", true)
			w.single(val, "v", true)
		})
		w.P("}")
	case f.Desc.IsList():
		w.list(f, v)
	case realOneof(f):
		w.P("if one,ok := x.", oneofStorage(f.Oneof), ".(*", f.GoIdent, "); ok && one != nil {")
		w.single(f, "one."+storage(f), true)
		w.P("}")
	default:
		w.P("if ", w.present(f, v), " {")
		if isPointer(f) {
			v = "*" + v
		}
		w.single(f, v, true)
		w.P("}")
	}
}

func (w writer) list(f *protogen.Field, v string) {
	packed := f.Desc.IsPacked()
	body := func() {
		if w.sizing {
			if width := constantSize(f); width != 0 {
				if !packed {
					width += protowire.SizeTag(f.Desc.Number())
				}
				w.P("n += len(", v, ") * ", width)
				return
			}
		}
		w.P("for _, item := range ", v, " {")
		w.single(f, "item", !packed)
		w.P("}")
	}
	if packed {
		w.P("if len(", v, ") > 0 {")
		w.delimited(f, body)
		w.P("}")
	} else {
		body()
	}
}

func (w writer) delimited(f *protogen.Field, body func()) {
	if w.sizing {
		w.P("n += ", protowire.SizeTag(f.Desc.Number()))
		w.P("before := n")
		body()
		w.P("n += ", w.wire("SizeVarint"), "(uint64(n-before))")
	} else {
		w.P("var start int; b,start = ", w.rt("StartBytes"), "(b,", f.Desc.Number(), ")")
		body()
		w.P("b = ", w.rt("FinishBytes"), "(b,start)")
	}
}

func constantSize(f *protogen.Field) int {
	switch wireType(f) {
	case protowire.Fixed32Type:
		return 4
	case protowire.Fixed64Type:
		return 8
	}
	if f.Desc.Kind() == protoreflect.BoolKind {
		return 1
	}
	return 0
}

func (w writer) varint(f *protogen.Field, v string) string {
	switch f.Desc.Kind() {
	case protoreflect.BoolKind:
		return w.wire("EncodeBool") + "(" + v + ")"
	case protoreflect.Sint32Kind, protoreflect.Sint64Kind:
		return w.wire("EncodeZigZag") + "(int64(" + v + "))"
	default:
		return "uint64(" + v + ")"
	}
}

func (w writer) single(f *protogen.Field, v string, tagged bool) {
	t := wireType(f)
	if w.sizing {
		if tagged {
			w.P("n += ", protowire.SizeTag(f.Desc.Number()))
		}
		switch {
		case constantSize(f) != 0:
			// A fixed-width key/value may otherwise be an unused range variable.
			if v == "k" || v == "v" {
				w.P("_ = ", v)
			}
			w.P("n += ", constantSize(f))
		case t == protowire.VarintType:
			w.P("n += ", w.wire("SizeVarint"), "(", w.varint(f, v), ")")
		case t == protowire.StartGroupType:
			w.P("n += ", v, ".ProtoSize(o) + ", protowire.SizeTag(f.Desc.Number()))
		case f.Message != nil:
			w.P("n += ", w.wire("SizeBytes"), "(", v, ".ProtoSize(o))")
		default:
			w.P("n += ", w.wire("SizeBytes"), "(len(", v, "))")
		}
		return
	}
	tag := protowire.Number(0)
	if tagged {
		tag = f.Desc.Number()
	}
	switch t {
	case protowire.VarintType:
		w.P("b = ", w.rt("AppendVarint"), "(b,", tag, ",", w.varint(f, v), ")")
	case protowire.Fixed32Type, protowire.Fixed64Type:
		width := "32"
		if t == protowire.Fixed64Type {
			width = "64"
		}
		cast := "uint" + width
		if f.Desc.Kind() == protoreflect.FloatKind || f.Desc.Kind() == protoreflect.DoubleKind {
			cast = w.math("Float" + width + "bits")
		}
		w.P("b = ", w.rt("AppendFixed"+width), "(b,", tag, ",", cast, "(", v, "))")
	default:
		switch f.Desc.Kind() {
		case protoreflect.StringKind:
			if strs.EnforceUTF8(f.Desc) {
				w.P("if !", w.validUTF8(), "(", v, ") { return b,", w.rt("ErrUTF8"), " }")
			}
			w.P("b = ", w.rt("AppendString"), "(b,", tag, ",", v, ")")
		case protoreflect.BytesKind:
			w.P("b = ", w.rt("AppendBytes"), "(b,", tag, ",", v, ")")
		default:
			w.P("{")
			body := func() {
				w.P("var err error; b,err = ", v, ".ProtoMarshal(b,o); if err != nil { return b,err }")
			}
			if t == protowire.BytesType {
				w.delimited(f, body)
			} else {
				w.P("b = ", w.wire("AppendTag"), "(b,", tag, ",", w.wire("StartGroupType"), ")")
				body()
				w.P("b = ", w.wire("AppendTag"), "(b,", tag, ",", w.wire("EndGroupType"), ")")
			}
			w.P("}")
		}
	}
}
