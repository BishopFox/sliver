package internal_static

import (
	"fmt"
	"math"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func genEnum(g *protogen.GeneratedFile, e *protogen.Enum) {
	g.P(e.Comments.Leading, "type ", e.GoIdent, " int32")
	g.P("const (")
	for _, v := range e.Values {
		g.P(v.Comments.Leading, v.GoIdent, " ", e.GoIdent, " = ", v.Desc.Number())
		if alias := v.PrefixedAlias.GoName; alias != "" && alias != v.GoIdent.GoName {
			g.P(alias, " = ", v.GoIdent)
		}
	}
	g.P(")")
	g.P("func (v ", e.GoIdent, ") Enum() *", e.GoIdent, " { return &v }")
	g.P("func (v ", e.GoIdent, ") String() string {")
	g.P("return ", protogen.GoImportPath("strconv").Ident("FormatInt"), "(int64(v), 10)")
	g.P("}")
}

func realOneof(f *protogen.Field) bool {
	return f.Oneof != nil && !f.Oneof.Desc.IsSynthetic()
}

// Messages and byte slices already distinguish absent from present-empty.
// A oneof wrapper represents the presence of its selected field.
func isPointer(f *protogen.Field) bool {
	return f.Desc.HasPresence() && !realOneof(f) && f.Message == nil && f.Desc.Kind() != protoreflect.BytesKind
}

func baseType(g *protogen.GeneratedFile, f *protogen.Field) string {
	switch f.Desc.Kind() {
	case protoreflect.BoolKind:
		return "bool"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return "int32"
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return "uint32"
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return "int64"
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "uint64"
	case protoreflect.FloatKind:
		return "float32"
	case protoreflect.DoubleKind:
		return "float64"
	case protoreflect.StringKind:
		return "string"
	case protoreflect.BytesKind:
		return "[]byte"
	case protoreflect.EnumKind:
		return g.QualifiedGoIdent(f.Enum.GoIdent)
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return "*" + g.QualifiedGoIdent(f.Message.GoIdent)
	default:
		panic("invalid field kind")
	}
}

func fieldType(g *protogen.GeneratedFile, f *protogen.Field) string {
	switch {
	case f.Desc.IsMap():
		return "map[" + baseType(g, f.Message.Fields[0]) + "]" + baseType(g, f.Message.Fields[1])
	case f.Desc.IsList():
		return "[]" + baseType(g, f)
	default:
		return baseType(g, f)
	}
}

// Preserve the names selected by upstream protogen for storage and getters.
// Static conveniences must yield to this API, never rename schema fields.
func accessor(f *protogen.Field) string { return f.GoName }

func storage(f *protogen.Field) string      { return f.GoName }
func oneofStorage(o *protogen.Oneof) string { return o.GoName }

// A oneof case's field is stored on its wrapper, not the parent message.
// Its getter is still part of the parent's upstream API.
func upstreamMember(m *protogen.Message, name string) bool {
	for _, f := range m.Fields {
		if (!realOneof(f) && name == storage(f)) || name == "Get"+accessor(f) {
			return true
		}
	}
	for _, o := range m.Oneofs {
		if !o.Desc.IsSynthetic() && (name == oneofStorage(o) || name == "Get"+o.GoName) {
			return true
		}
	}
	return false
}

func optionalMethod(m *protogen.Message, name string) bool { return !upstreamMember(m, name) }

// Fixed codec hooks are needed for staticproto.Message. Reject conflicts
// explicitly instead of silently changing the upstream API or emitting Go
// that cannot compile. ProtoExtensions is only a hook on extendable messages.
func checkMethodNames(m *protogen.Message) error {
	names := []string{"Reset", "ProtoNew", "ProtoValid", "ProtoEqual", "ProtoMerge",
		"ProtoSize", "ProtoMarshal", "ProtoUnmarshal", "ProtoCheck", "ProtoUnknown", "ProtoSetUnknown"}
	if extendable(m) {
		names = append(names, "ProtoExtensions")
	}
	for _, name := range names {
		if upstreamMember(m, name) {
			return fmt.Errorf("mode=static: %s: upstream Go member %s conflicts with required codec hook %s; schema names are preserved (use mode=upstream or change the schema)", m.Desc.FullName(), name, name)
		}
	}
	return nil
}

func genMessage(g *protogen.GeneratedFile, m *protogen.Message) {
	g.P(m.Comments.Leading, "type ", m.GoIdent, " struct {")
	for _, f := range m.Fields {
		if realOneof(f) {
			if o := f.Oneof; o.Fields[0] == f {
				g.P(o.Comments.Leading, oneofStorage(o), " is", o.GoIdent.GoName)
			}
			continue
		}
		typ := fieldType(g, f)
		if isPointer(f) {
			typ = "*" + typ
		}
		g.P(f.Comments.Leading, storage(f), " ", typ)
	}
	g.P("unknownFields []byte")
	g.P("}")
	g.P("func (x *", m.GoIdent, ") Reset() { *x = ", m.GoIdent, "{} }")
	g.P("func (x *", m.GoIdent, ") ProtoUnknown() []byte { if x == nil { return nil }; return x.unknownFields }")
	g.P("func (x *", m.GoIdent, ") ProtoSetUnknown(v []byte) { x.unknownFields = v }")
	if optionalMethod(m, "GetUnknown") {
		g.P("func (x *", m.GoIdent, ") GetUnknown() []byte { return x.ProtoUnknown() }")
	}
	if optionalMethod(m, "GetUnknown") && optionalMethod(m, "SetUnknown") {
		g.P("func (x *", m.GoIdent, ") SetUnknown(v []byte) { x.ProtoSetUnknown(v) }")
	}
	for _, o := range m.Oneofs {
		if o.Desc.IsSynthetic() {
			continue
		}
		group := "is" + o.GoIdent.GoName
		g.P("type ", group, " interface { ", group, "() }")
		for _, f := range o.Fields {
			g.P(f.Comments.Leading, "type ", f.GoIdent, " struct { ", f.GoName, " ", baseType(g, f), " }")
			g.P("func (*", f.GoIdent, ") ", group, "() {}")
		}
		g.P("func (x *", m.GoIdent, ") Get", o.GoName, "() ", group, " { if x == nil { return nil }; return x.", oneofStorage(o), " }")
		if optionalMethod(m, "Has"+o.GoName) {
			g.P("func (x *", m.GoIdent, ") Has", o.GoName, "() bool { return x.Get", o.GoName, "() != nil }")
		}
		if optionalMethod(m, "Clear"+o.GoName) {
			g.P("func (x *", m.GoIdent, ") Clear", o.GoName, "() { x.", oneofStorage(o), " = nil }")
		}
	}
	for _, f := range m.Fields {
		genAccessors(g, m, f)
	}
}

func genAccessors(g *protogen.GeneratedFile, m *protogen.Message, f *protogen.Field) {
	typ, name, member := fieldType(g, f), accessor(f), storage(f)
	fallback := genDefault(g, m, f)
	g.P("func (x *", m.GoIdent, ") Get", name, "() ", typ, " {")
	switch {
	case realOneof(f):
		g.P("if w, ok := x.Get", f.Oneof.GoName, "().(*", f.GoIdent, "); ok && w != nil { return w.", name, " }")
	case isPointer(f):
		g.P("if x != nil && x.", member, " != nil { return *x.", member, " }")
	case f.Desc.HasDefault(): // bytes
		g.P("if x != nil && x.", member, " != nil { return x.", member, " }")
	default:
		g.P("if x != nil { return x.", member, " }")
	}
	g.P("return ", fallback)
	g.P("}")
	if optionalMethod(m, "Set"+name) {
		g.P("func (x *", m.GoIdent, ") Set", name, "(v ", typ, ") {")
		genSetter(g, f, "v")
		g.P("}")
	}
	if realOneof(f) {
		if optionalMethod(m, "Has"+name) {
			g.P("func (x *", m.GoIdent, ") Has", name, "() bool { w, _ := x.Get", f.Oneof.GoName, "().(*", f.GoIdent, "); return w != nil }")
		}
		if optionalMethod(m, "Clear"+name) {
			g.P("func (x *", m.GoIdent, ") Clear", name, "() { if w, _ := x.Get", f.Oneof.GoName, "().(*", f.GoIdent, "); w != nil { x.", oneofStorage(f.Oneof), " = nil } }")
		}
	} else if f.Desc.HasPresence() {
		if optionalMethod(m, "Has"+name) {
			g.P("func (x *", m.GoIdent, ") Has", name, "() bool { return x != nil && x.", member, " != nil }")
		}
		if optionalMethod(m, "Clear"+name) {
			g.P("func (x *", m.GoIdent, ") Clear", name, "() { x.", member, " = nil }")
		}
	}
}

// Share assignment semantics between optional setters and the wire decoder.
// The decoder must not depend on conveniences that may have been omitted.
func genSetter(g *protogen.GeneratedFile, f *protogen.Field, value string) {
	if f.Desc.HasPresence() && f.Desc.Kind() == protoreflect.BytesKind {
		g.P("if ", value, " == nil { ", value, " = []byte{} }")
	}
	switch {
	case realOneof(f):
		if f.Message != nil {
			g.P("if ", value, " == nil { x.", oneofStorage(f.Oneof), " = nil; return }")
		}
		g.P("x.", oneofStorage(f.Oneof), " = &", f.GoIdent, "{", storage(f), ": ", value, "}")
	case isPointer(f):
		g.P("x.", storage(f), " = &", value)
	default:
		g.P("x.", storage(f), " = ", value)
	}
}

func defaultName(m *protogen.Message, f *protogen.Field) string {
	if f.Desc.IsExtension() {
		return "Default_" + f.GoIdent.GoName
	}
	return "Default_" + m.GoIdent.GoName + "_" + accessor(f)
}

func defaultKind(f *protogen.Field) string {
	switch f.Desc.Kind() {
	case protoreflect.BytesKind, protoreflect.StringKind:
		return "var"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		v := f.Desc.Default().Float()
		if math.IsNaN(v) || math.IsInf(v, 0) || (v == 0 && math.Signbit(v)) {
			return "var"
		}
	}
	return "const"
}

// genDefault emits explicit proto2/editions defaults and returns the expression
// used by a getter on an unset field or nil receiver.
func genDefault(g *protogen.GeneratedFile, m *protogen.Message, f *protogen.Field) string {
	if f.Desc.IsList() || f.Desc.IsMap() || f.Message != nil {
		return "nil"
	}
	if !f.Desc.HasDefault() {
		switch f.Desc.Kind() {
		case protoreflect.BytesKind:
			return "nil"
		case protoreflect.StringKind:
			return `""`
		case protoreflect.BoolKind:
			return "false"
		case protoreflect.EnumKind:
			return fmt.Sprintf("%s(%d)", baseType(g, f), f.Enum.Values[0].Desc.Number())
		default:
			return "0"
		}
	}
	name := defaultName(m, f)
	def := f.Desc.Default()
	value := fmt.Sprint(def.Interface())
	switch f.Desc.Kind() {
	case protoreflect.BytesKind:
		g.P("var ", name, " []byte")
		return "append([]byte(nil), " + name + "...)"
	case protoreflect.StringKind:
		g.P("var ", name, " string")
		return name
	case protoreflect.DoubleKind, protoreflect.FloatKind:
		const mathPkg = protogen.GoImportPath("math")
		switch v := def.Float(); {
		case math.IsNaN(v):
			value = g.QualifiedGoIdent(mathPkg.Ident("NaN")) + "()"
		case math.IsInf(v, 0):
			value = g.QualifiedGoIdent(mathPkg.Ident("Inf")) + fmt.Sprintf("(%d)", int(math.Copysign(1, v)))
		case v == 0 && math.Signbit(v):
			value = g.QualifiedGoIdent(mathPkg.Ident("Copysign")) + "(0, -1)"
		}
	}
	g.P(defaultKind(f), " ", name, " = ", baseType(g, f), "(", value, ")")
	return name
}
