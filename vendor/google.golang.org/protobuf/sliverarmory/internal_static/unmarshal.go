package internal_static

import (
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/internal/strs"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Validate required fields after parsing the entire message. Multiple wire
// occurrences of a singular submessage can supply different required fields.
func (c codec) unmarshal(m *protogen.Message) {
	name := m.GoIdent.GoName
	opts := c.rt("UnmarshalOptions")
	if m.Desc != nil {
		c.P("func (x *", name, ") Unmarshal(b []byte) error {return ", c.rt("Unmarshal"), "(b,x)}")
		c.P("// UnmarshalMerge merges partial wire data, deferring required-field checks to the caller.")
		c.P("func (x *", name, ") UnmarshalMerge(b []byte,depth int)error{return x.ProtoUnmarshal(b,", opts, "{RecursionLimit:depth})}")
		c.P("func (x *", name, ") CheckInitialized()error{return x.ProtoCheck(", opts, "{RecursionLimit:", c.rt("RecursionLimit"), "})}")
	}
	c.P("func (x *", name, ") ProtoUnmarshal(b []byte,o ", opts, ")error{")
	c.P("if x==nil{return ", c.rt("ErrNil"), "}")
	c.P("if o.RecursionLimit<=0{return ", c.rt("ErrDepth"), "}")
	c.P("o.RecursionLimit--")
	c.P("d:=", c.rt("Decoder"), "{Rest:b}")
	c.P("for d.Next(){")
	if len(m.Fields) > 0 {
		c.P("switch d.Number {")
		for _, f := range m.Fields {
			c.P("case ", f.Desc.Number(), ":")
			c.decodeField(f)
			c.P("continue")
		}
		c.P("}")
	}
	c.P("if !o.DiscardUnknown {")
	c.P("x.unknownFields=", c.rt("AppendUnknown"), "(x.unknownFields,d.Raw)")
	if extendable(m) {
		c.P("}else if err:=o.KeepExtension(x,&d);err!=nil{return err")
	}
	c.P("}")
	c.P("}")
	c.P("return d.Err")
	c.P("}")
	c.P("func (x *", name, ") ProtoCheck(o ", opts, ") error {")

	// A scalar-only message with no required fields always passes, even
	// for a nil receiver. Leave just a return so the compiler can inline it.
	for _, f := range m.Fields {
		if extendable(m) || f.Desc.Cardinality() == protoreflect.Required || f.Message != nil {
			c.checkNil(m, "")
			break
		}
	}
	for _, f := range m.Fields {
		if f.Desc.Cardinality() == protoreflect.Required {
			c.P("if !o.AllowPartial && x.", storage(f), "==nil {return ", c.rt("Missing"), "(", f.Desc.Number(), ")}")
		}
		child := f.Message
		if f.Desc.IsMap() {
			child = f.Message.Fields[1].Message
		}
		if child == nil {
			continue
		}
		if f.Desc.IsList() || f.Desc.IsMap() {
			c.P("for _, child:=range x.", storage(f), " { if err:=child.ProtoCheck(o.Child());err!=nil{return err} }")
		} else {
			c.P("if child:=x.Get", accessor(f), "(); child!=nil { if err:=child.ProtoCheck(o.Child());err!=nil{return err} }")
		}
	}
	if extendable(m) {
		c.P("return o.CheckExtensions(x)")
	} else {
		c.P("return nil")
	}
	c.P("}")
}

func (c codec) decodeField(f *protogen.Field) {
	dst := "x." + storage(f)
	// Readers accept both representations, independent of the writer's preference.
	if f.Desc.IsList() && packable(f) {
		t := wireType(f)
		c.P("if d.Type!=", t, " && d.Type!=", c.wire("BytesType"), " {break}")
		c.P(dst, "=", c.rt("AppendScalars"), "(", dst, ", &d,", t, ",func(bits uint64) ", baseType(c.GeneratedFile, f), " {return ", c.scalar(f, "bits", ""), "})")
		return
	}
	// As in upstream Go, a known number with another wire type is unknown.
	c.P("if d.Type!=", wireType(f), " {break}")
	switch {
	case f.Desc.IsMap():
		c.decodeMap(f, dst)
	case f.Message != nil:
		switch {
		case f.Desc.IsList():
			c.P("item:=new(", f.Message.GoIdent, ")")
			c.mergeChild("item", "d.Bytes")
			c.P(dst, "=append(", dst, ",item)")
		case realOneof(f):
			c.P("child:=x.Get", accessor(f), "(); if child==nil { child=new(", f.Message.GoIdent, "); x.Set", accessor(f), "(child) }")
			c.mergeChild("child", "d.Bytes")
		default:
			c.P("if ", dst, "==nil {", dst, "=new(", f.Message.GoIdent, ")}")
			c.mergeChild(dst, "d.Bytes")
		}
	default:
		v := c.scalar(f, "d.Bits", "d.Bytes")
		if f.Desc.IsList() {
			c.P(dst, "=append(", dst, ",", v, ")")
		} else {
			c.P("x.Set", accessor(f), "(", v, ")")
		}
	}
}

func (c codec) mergeChild(dst, b string) {
	c.P("if err:=", dst, ".ProtoUnmarshal(", b, ",o); err!=nil {return err}")
}

func (c codec) decodeMap(f *protogen.Field, dst string) {
	key, value := f.Message.Fields[0], f.Message.Fields[1]
	c.P("var k ", baseType(c.GeneratedFile, key))
	if value.Message != nil {
		c.P("v:=new(", value.Message.GoIdent, ")")
	} else {
		c.P("var v ", baseType(c.GeneratedFile, value))
	}
	c.P("entry:=", c.rt("Decoder"), "{Rest:d.Bytes}")
	c.P("for entry.Next(){ switch {")
	c.P("case entry.Number==1 && entry.Type==", wireType(key), ":")
	c.P("k=", c.scalar(key, "entry.Bits", "entry.Bytes"))
	c.P("case entry.Number==2 && entry.Type==", wireType(value), ":")
	if value.Message != nil {
		c.mergeChild("v", "entry.Bytes")
	} else {
		c.P("v=", c.scalar(value, "entry.Bits", "entry.Bytes"))
	}
	c.P("} }")
	c.P("if entry.Err!=nil {return entry.Err}")
	c.P("if ", dst, "==nil {", dst, "=make(", fieldType(c.GeneratedFile, f), ")}")
	c.P(dst, "[k]=v")
}

func (c codec) scalar(f *protogen.Field, bits, data string) string {
	switch f.Desc.Kind() {
	case protoreflect.StringKind:
		if strs.EnforceUTF8(f.Desc) {
			c.P("if !", protogen.GoImportPath("unicode/utf8").Ident("Valid"), "(", data, "){ return ", c.rt("ErrUTF8"), "}")
		}
		return "string(" + data + ")"
	case protoreflect.BytesKind:
		// Preserve explicit empty bytes and don't retain the input buffer.
		return "append([]byte{}," + data + "...)"
	case protoreflect.FloatKind:
		return c.math("Float32frombits") + "(uint32(" + bits + "))"
	case protoreflect.DoubleKind:
		return c.math("Float64frombits") + "(" + bits + ")"
	case protoreflect.BoolKind:
		return bits + "!=0"
	case protoreflect.Sint32Kind, protoreflect.Sint64Kind:
		bits = c.wire("DecodeZigZag") + "(" + bits + ")"
	}
	return baseType(c.GeneratedFile, f) + "(" + bits + ")"
}
