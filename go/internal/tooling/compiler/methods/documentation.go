package methods

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"golang.org/x/tools/go/packages"
)

type documentedSource struct {
	pkg  *packages.Package
	node ast.Node
	doc  *ast.CommentGroup
}

func indexDocumentation(loaded loaded) map[types.Object]documentedSource {
	sources := map[types.Object]documentedSource{}
	roots := make([]*packages.Package, 0, len(loaded.packages))
	for _, pkg := range loaded.packages {
		roots = append(roots, pkg)
	}
	packages.Visit(roots, nil, func(pkg *packages.Package) {
		if len(pkg.Syntax) == 0 || pkg.TypesInfo == nil {
			return
		}
		record := func(name *ast.Ident, node ast.Node, doc *ast.CommentGroup) {
			if object := pkg.TypesInfo.Defs[name]; object != nil {
				sources[object] = documentedSource{pkg: pkg, node: node, doc: doc}
			}
		}
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				switch decl := decl.(type) {
				case *ast.FuncDecl:
					record(decl.Name, decl, decl.Doc)
				case *ast.GenDecl:
					if decl.Tok != token.TYPE {
						continue
					}
					for _, spec := range decl.Specs {
						spec := spec.(*ast.TypeSpec)
						doc := spec.Doc
						if doc == nil && !decl.Lparen.IsValid() {
							doc = decl.Doc
						}
						record(spec.Name, spec, doc)
						if structure, ok := spec.Type.(*ast.StructType); ok {
							for _, field := range structure.Fields.List {
								for _, name := range field.Names {
									record(name, field, field.Doc)
								}
							}
						}
					}
				}
			}
		}
	})
	return sources
}

func (in *interpreter) describe(object types.Object, location ir.Description, fallback ast.Node) {
	if object == nil {
		return
	}
	location.GoName = object.Name()
	location.Span = in.span(fallback)
	if source, ok := in.documentation[object]; ok {
		start, end := source.pkg.Fset.Position(source.node.Pos()), source.pkg.Fset.Position(source.node.End())
		location.Span = sourceSpan(start.Filename, start.Line, start.Column, end.Line, end.Column, source.pkg, in.config)
		location.Text = strings.TrimSpace(source.doc.Text())
	}
	in.descriptions = append(in.descriptions, location)
}

func (in *interpreter) describeOperation(id ir.ExtensionID, resolver ast.Expr, args types.Type) {
	reference, valid := in.resolveCallable(resolver, "")
	if !valid {
		return
	}
	in.describe(reference.function, ir.Description{Extension: id}, resolver)
	structure, ok := args.Underlying().(*types.Struct)
	if !ok {
		return
	}
	for i := 0; i < structure.NumFields(); i++ {
		field := structure.Field(i)
		name, valid := graphQLArgumentName(field.Name(), structure.Tag(i))
		if valid {
			in.describe(field, ir.Description{Extension: id, Argument: name}, resolver)
		}
	}
}
