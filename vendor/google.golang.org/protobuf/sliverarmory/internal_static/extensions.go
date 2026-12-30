package internal_static

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
)

// Extensions are typed keys rather than global registrations. Reuse the field
// decoder for each key so that packed lists and submessage merges behave the
// same as normal fields. No extension code is reachable unless the key is used.
func genExtension(g *protogen.GeneratedFile, x *protogen.Extension) error {
	if strings.HasPrefix(string(x.Extendee.GoIdent.GoImportPath), "google.golang.org/protobuf/types/") {
		return fmt.Errorf("mode=static: extension %s requires a static extendee", x.Desc.FullName())
	}
	if err := checkFieldType(x); err != nil {
		return err
	}
	c := codec{g}
	t := fieldType(g, x)
	wrapper := x.GoIdent.GoImportPath.Ident("extension_" + x.GoIdent.GoName)
	f := *x
	f.GoName = "Value"
	m := &protogen.Message{GoIdent: wrapper, Fields: []*protogen.Field{&f}}
	typ := t
	if isPointer(&f) {
		typ = "*" + typ
	}
	c.P("type ", wrapper, " struct {Value ", typ, "; unknownFields []byte}")
	c.P("func (x *", wrapper, ") Reset(){ *x=", wrapper, "{} }")
	genAccessors(g, m, &f)
	c.unmarshal(m)
	c.P("var E_", x.GoIdent.GoName, " = &", c.rt("Extension"), "[*", x.Extendee.GoIdent, ",", t, "]{")
	c.P("Number:", x.Desc.Number(), ", WireType:", wireType(x), ", Packable:", x.Desc.IsList() && packable(x), ",")
	c.P("Encode:func(v ", t, ",o ", c.rt("MarshalOptions"), ")([]byte,error){ var b []byte")
	w := writer{codec: c}
	if x.Desc.IsList() {
		w.list(x, "v")
	} else {
		w.single(x, "v", true)
	}
	c.P("return b,nil },")
	c.P("Decode:func(b []byte,o ", c.rt("UnmarshalOptions"), ")(", t, ",error){var x ", wrapper)
	c.P("err:=x.ProtoUnmarshal(b,o);if err==nil{err=x.ProtoCheck(o)};return x.GetValue(),err},")
	c.P("Equal:func(a,b ", t, ")bool {var x,y ", wrapper, "; x.SetValue(a); y.SetValue(b)")
	c.equalField(&f)
	c.P("return true},")
	c.P("}")
	return nil
}

// Only reference keys compiled in the same Go package. An imported extension
// cannot be referenced from its extendee without creating an import cycle.
func localExtensions(gen *protogen.Plugin) map[*protogen.Message][]*protogen.Extension {
	keys := make(map[*protogen.Message][]*protogen.Extension)
	var collect func([]*protogen.Message, []*protogen.Extension)
	collect = func(ms []*protogen.Message, xs []*protogen.Extension) {
		for _, x := range xs {
			if x.Extendee.GoIdent.GoImportPath == x.GoIdent.GoImportPath {
				keys[x.Extendee] = append(keys[x.Extendee], x)
			}
		}
		for _, m := range ms {
			collect(m.Messages, m.Extensions)
		}
	}
	for _, f := range gen.Files {
		if f.Generate {
			collect(f.Messages, f.Extensions)
		}
	}
	for _, xs := range keys {
		slices.SortFunc(xs, func(a, b *protogen.Extension) int { return cmp.Compare(a.Desc.Number(), b.Desc.Number()) })
	}
	return keys
}

func (c codec) extensionKeys(m *protogen.Message, keys []*protogen.Extension) {
	if !extendable(m) {
		return
	}
	c.P("func (*", m.GoIdent, ") ProtoExtensions() []", c.rt("ExtensionType"), " {")
	c.P("return []", c.rt("ExtensionType"), "{")
	for _, x := range keys {
		c.P("E_", x.GoIdent.GoName, ",")
	}
	c.P("}}")
}

func extendable(m *protogen.Message) bool {
	return m.Desc != nil && m.Desc.ExtensionRanges().Len() > 0
}
