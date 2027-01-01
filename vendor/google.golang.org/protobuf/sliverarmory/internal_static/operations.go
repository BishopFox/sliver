package internal_static

import (
	"strconv"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Emit typed field operations. Cloning is a merge into a fresh instance, so
// even partially initialized messages and unknown bytes can be copied.
func (c codec) operations(m *protogen.Message) {
	name := m.GoIdent
	msg := c.rt("Message")
	c.P("func (*", name, ") ProtoNew() ", msg, " { return new(", name, ") }")
	c.P("func (x *", name, ") ProtoValid() bool { return x != nil }")

	c.P("func (x *", name, ") ProtoEqual(other ", msg, ") bool {")
	c.P("y,ok:=other.(*", name, "); if !ok { return false }")
	c.P("if x==y { return true }; if x==nil || y==nil { return false }")
	for _, f := range m.Fields {
		c.equalField(f)
	}
	if extendable(m) {
		c.P("return ", c.rt("EqualExtensions"), "(x,y)")
	} else {
		c.P("return ", c.rt("EqualUnknown"), "(x.unknownFields,y.unknownFields)")
	}
	c.P("}")

	c.P("func (x *", name, ") ProtoMerge(src ", msg, ") {")
	c.P("if x==nil { panic(", c.rt("ErrNil"), ") }")
	// A mismatched concrete type is a caller error, just as for proto.Merge.
	c.P("y:=src.(*", name, "); if y==nil {return}")
	for _, f := range m.Fields {
		c.mergeField(f)
	}
	c.P("x.unknownFields=", c.rt("AppendUnknown"), "(x.unknownFields,y.unknownFields)")
	c.P("}")
}

func (c codec) equalField(f *protogen.Field) {
	field := "." + storage(f)
	x, y := "x"+field, "y"+field
	switch {
	case f.Desc.IsMap():
		c.P("if len(", x, ")!=len(", y, ") { return false }")
		c.P("for k,a:=range ", x, " { b,ok:=", y, "[k]; if !ok || !(", c.equalValue(f.Message.Fields[1], "a", "b", true), ") {return false} }")
	case f.Desc.IsList():
		c.P("if len(", x, ")!=len(", y, ") { return false }")
		c.P("for i,a:=range ", x, " { if !(", c.equalValue(f, "a", y+"[i]", true), ") {return false} }")
	case realOneof(f):
		group := oneofStorage(f.Oneof)
		c.P("{ a,_:=x.", group, ".(*", f.GoIdent, "); b,_:=y.", group, ".(*", f.GoIdent, ")")
		c.P("if (a==nil)!=(b==nil) || a!=nil && !(", c.equalValue(f, "a"+field, "b"+field, true), ") {return false} }")
	case isPointer(f):
		c.P("if (", x, "==nil)!=(", y, "==nil) || ", x, "!=nil && !(", c.equalValue(f, "*"+x, "*"+y, false), ") {return false}")
	default:
		if f.Desc.Kind() == protoreflect.BytesKind && f.Desc.HasPresence() {
			c.P("if (", x, "==nil)!=(", y, "==nil) {return false}")
		}
		c.P("if !(", c.equalValue(f, x, y, false), ") {return false}")
	}
}

// An element's presence is determined by its container. In contrast, a
// singular message distinguishes nil from a valid, empty message.
func (c codec) equalValue(f *protogen.Field, x, y string, element bool) string {
	switch f.Desc.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if element {
			return c.rt("EqualElement") + "(" + x + "," + y + ")"
		}
		return x + ".ProtoEqual(" + y + ")"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		implicit := !element && !f.Desc.HasPresence()
		return c.rt("EqualFloat") + "(float64(" + x + "),float64(" + y + ")," + strconv.FormatBool(implicit) + ")"
	case protoreflect.BytesKind:
		return c.QualifiedGoIdent(protogen.GoImportPath("bytes").Ident("Equal")) + "(" + x + "," + y + ")"
	default:
		return x + "==" + y
	}
}

func (c codec) mergeField(f *protogen.Field) {
	field := "." + storage(f)
	x, y := "x"+field, "y"+field
	switch {
	case f.Desc.IsMap():
		c.P("if len(", y, ")!=0 {")
		c.P("if ", x, "==nil {", x, "=make(", fieldType(c.GeneratedFile, f), ",len(", y, "))}")
		c.P("for k,v:=range ", y, " {")
		c.P(x, "[k]=", c.copyElement(f.Message.Fields[1], "v"))
		c.P("} }")
	case f.Desc.IsList():
		if f.Message == nil && f.Desc.Kind() != protoreflect.BytesKind {
			c.P(x, "=append(", x, ",", y, "...)")
		} else {
			c.P("for _,v:=range ", y, " {")
			c.P(x, "=append(", x, ",", c.copyElement(f, "v"), ")")
			c.P("}")
		}
	case realOneof(f):
		group := oneofStorage(f.Oneof)
		c.P("if v,_:=y.", group, ".(*", f.GoIdent, "); v!=nil {")
		if f.Message != nil {
			// The same message case merges. A different case replaces the
			// previous wrapper, even when the new payload is an empty message.
			c.P("one,_:=x.", group, ".(*", f.GoIdent, ")")
			c.P("if one==nil {one=new(", f.GoIdent, ");x.", group, "=one}")
			c.mergeMessageField(f, "one"+field, "v"+field)
		} else {
			c.P("x.", group, "=&", f.GoIdent, "{", storage(f), ":", c.copyElement(f, "v"+field), "}")
		}
		c.P("}")
	default:
		c.P("if ", writer{codec: c}.present(f, y), " {")
		switch {
		case f.Message != nil:
			c.mergeMessageField(f, x, y)
		case isPointer(f):
			c.P(x, "=", c.rt("Ptr"), "(*", y, ")")
		default:
			c.P(x, "=", c.copyElement(f, y))
		}
		c.P("}")
	}
}

func (c codec) mergeMessageField(f *protogen.Field, dst, src string) {
	typ := strings.TrimPrefix(baseType(c.GeneratedFile, f), "*")
	c.P("if ", dst, "==nil {", dst, "=new(", typ, ")}")
	c.P(dst, ".ProtoMerge(", src, ")")
}

// Map entries and list elements are always copied into independent storage.
func (c codec) copyElement(f *protogen.Field, src string) string {
	if f.Message != nil {
		typ := strings.TrimPrefix(baseType(c.GeneratedFile, f), "*")
		c.P("child:=new(", typ, "); child.ProtoMerge(", src, ")")
		return "child"
	}
	if f.Desc.Kind() == protoreflect.BytesKind {
		return "append([]byte{}," + src + "...)"
	}
	return src
}
