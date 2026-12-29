package pipeline

import (
	"fmt"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
	"github.com/vektah/gqlparser/v2/validator"
)

func documentWriteRoots(compilation ir.CompilationIR) map[string]bool {
	roots := make(map[string]bool)
	for _, model := range compilation.Contract.Models {
		if model.Exposed {
			for _, name := range []string{model.Roots.Create, model.Roots.Update, model.Roots.Upsert, model.Roots.UpdateMany} {
				if name != "" {
					roots[name] = true
				}
			}
		}
	}
	return roots
}

func reviewedDocumentWrites(sdl string, document catalog.Document, roots map[string]bool) ([]string, error) {
	parsed, err := parser.ParseQuery(&ast.Source{Name: document.SourceName, Input: document.Source})
	if err != nil {
		return nil, err
	}
	selected := parsed.Operations.ForName(document.OperationName)
	if selected == nil || selected.Operation != ast.Mutation || len(roots) == 0 {
		return nil, nil
	}
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "golem.graphql", Input: sdl})
	if err != nil {
		return nil, err
	}
	if failures := validator.Validate(schema, parsed); len(failures) != 0 {
		return nil, failures
	}
	var fields []string
	visited := make(map[string]bool)
	var visit func(ast.SelectionSet) error
	visit = func(selections ast.SelectionSet) error {
		for _, raw := range selections {
			switch selection := raw.(type) {
			case *ast.Field:
				if !roots[selection.Name] {
					continue
				}
				for _, argument := range selection.Arguments {
					if argument.Name != "data" && argument.Name != "create" && argument.Name != "update" {
						continue
					}
					path := selection.Alias + "." + argument.Name
					names, err := writeInputPaths(schema, argument.Value, selection.Definition.Arguments.ForName(argument.Name).Type, path)
					if err != nil {
						return err
					}
					fields = append(fields, names...)
				}
			case *ast.InlineFragment:
				if err := visit(selection.SelectionSet); err != nil {
					return err
				}
			case *ast.FragmentSpread:
				if visited[selection.Name] {
					continue
				}
				visited[selection.Name] = true
				if err := visit(selection.Definition.SelectionSet); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(selected.SelectionSet); err != nil {
		return nil, err
	}
	return fields, nil
}

func writeInputPaths(schema *ast.Schema, value *ast.Value, typ *ast.Type, path string) ([]string, error) {
	definition := schema.Types[typ.Name()]
	if definition.Kind != ast.InputObject {
		return []string{path}, nil
	}
	if value.Kind == ast.Variable {
		if strings.Count(path, ".") != 1 {
			return nil, fmt.Errorf("MCP mutation %s must specify nested writes in the operation document", path)
		}
		paths := make([]string, 0, len(definition.Fields))
		for _, field := range definition.Fields {
			if schema.Types[field.Type.Name()].Kind == ast.InputObject {
				return nil, fmt.Errorf("MCP mutation %s must specify writable fields explicitly because %s.%s accepts nested data", path, definition.Name, field.Name)
			}
			paths = append(paths, path+"."+field.Name)
		}
		return paths, nil
	}
	if value.Kind == ast.ListValue {
		var paths []string
		for _, item := range value.Children {
			items, err := writeInputPaths(schema, item.Value, typ.Elem, path+"[]")
			if err != nil {
				return nil, err
			}
			paths = append(paths, items...)
		}
		return paths, nil
	}
	var paths []string
	for _, child := range value.Children {
		items, err := writeInputPaths(schema, child.Value, definition.Fields.ForName(child.Name).Type, path+"."+child.Name)
		if err != nil {
			return nil, err
		}
		paths = append(paths, items...)
	}
	return paths, nil
}
