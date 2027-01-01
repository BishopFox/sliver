package internal_static

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
)

// protogen avoids duplicate imports but doesn't know our local identifiers.
// Bind a file-local type alias before a receiver or temporary can shadow
// the import (e.g. x.Item inside a method with receiver x). Shallow copies
// keep the foreign declarations intact for their own generated files.
func bindImports(g *protogen.GeneratedFile, file *protogen.File) {
	aliases := map[protogen.GoIdent]protogen.GoIdent{}
	alias := func(id protogen.GoIdent) protogen.GoIdent {
		if id.GoImportPath == file.GoImportPath {
			return id
		}
		name := g.QualifiedGoIdent(id)
		pkg, _, _ := strings.Cut(name, ".")
		switch pkg {
		case "x", "y", "m", "b", "n", "d", "v", "k", "o", "e", "a", "i", "ok", "err",
			"depth", "child", "item", "one", "entry", "bits", "before", "start",
			"other", "src", "dst", "key", "value", "keys", "opts", "raw", "ext":
		default:
			return id
		}
		if a, ok := aliases[id]; ok {
			return a
		}
		local := file.GoImportPath.Ident(fmt.Sprintf("_%s_type%d", file.GoDescriptorIdent.GoName, len(aliases)))
		aliases[id] = local
		g.P("type ", local, " = ", name)
		return local
	}
	visit := func(f *protogen.Field) {
		if f.Message != nil {
			if a := alias(f.Message.GoIdent); a != f.Message.GoIdent {
				local := *f.Message
				local.GoIdent = a
				f.Message = &local
			}
		}
		if f.Enum != nil {
			if a := alias(f.Enum.GoIdent); a != f.Enum.GoIdent {
				local := *f.Enum
				local.GoIdent = a
				f.Enum = &local
			}
		}
	}
	var walk func([]*protogen.Message, []*protogen.Extension)
	walk = func(messages []*protogen.Message, extensions []*protogen.Extension) {
		for _, x := range extensions {
			visit(x)
		}
		for _, m := range messages {
			for _, f := range m.Fields {
				visit(f)
			}
			walk(m.Messages, m.Extensions)
		}
	}
	walk(file.Messages, file.Extensions)
}
