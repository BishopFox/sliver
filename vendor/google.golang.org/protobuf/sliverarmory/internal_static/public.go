package internal_static

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
)

// Forward the exported declarations of directly public imports, as protoc-gen-go
// does. Enumerating the schema keeps private codec helpers and synthetic map
// entries out of the public API.
func genPublicImports(gen *protogen.Plugin, g *protogen.GeneratedFile, file *protogen.File) error {
	imports := file.Desc.Imports()
	var owners map[string]string
	for i := 0; i < imports.Len(); i++ {
		imp := imports.Get(i)
		if !imp.IsPublic {
			continue
		}
		src := gen.FilesByPath[imp.Path()]
		if src == nil {
			return fmt.Errorf("mode=static: missing public import %q", imp.Path())
		}
		if src.GoImportPath == file.GoImportPath {
			continue
		}
		p := src.GoImportPath
		if strings.HasPrefix(string(p), "google.golang.org/protobuf/types/") && ImportPath(p) == p {
			return fmt.Errorf("mode=static: public import %q needs a static package (use an M mapping)", imp.Path())
		}
		if owners == nil {
			owners = make(map[string]string)
			publicDeclarations(file, func(_, name string) { owners[name] = file.Desc.Path() })
		}
		var conflict error
		publicDeclarations(src, func(kind, name string) {
			if conflict != nil {
				return
			}
			if prev, ok := owners[name]; ok {
				conflict = fmt.Errorf("mode=static: public import %q declares %s already declared by %q", imp.Path(), name, prev)
				return
			}
			owners[name] = imp.Path()
			g.P(kind, " ", name, " = ", p.Ident(name))
		})
		if conflict != nil {
			return conflict
		}
	}
	return nil
}

func publicDeclarations(file *protogen.File, emit func(kind, name string)) {
	enums := func(es []*protogen.Enum) {
		for _, e := range es {
			emit("type", e.GoIdent.GoName)
			for _, v := range e.Values {
				emit("const", v.GoIdent.GoName)
				if alias := v.PrefixedAlias.GoName; alias != "" && alias != v.GoIdent.GoName {
					emit("const", alias)
				}
			}
		}
	}
	extensions := func(xs []*protogen.Extension) {
		for _, x := range xs {
			emit("var", "E_"+x.GoIdent.GoName)
		}
	}
	var messages func([]*protogen.Message)
	messages = func(ms []*protogen.Message) {
		for _, m := range ms {
			if m.Desc.IsMapEntry() {
				continue
			}
			emit("type", m.GoIdent.GoName)
			for _, f := range m.Fields {
				if realOneof(f) {
					emit("type", f.GoIdent.GoName)
				}
				if f.Desc.HasDefault() {
					emit(defaultKind(f), defaultName(m, f))
				}
			}
			enums(m.Enums)
			extensions(m.Extensions)
			messages(m.Messages)
		}
	}
	enums(file.Enums)
	extensions(file.Extensions)
	messages(file.Messages)
}
