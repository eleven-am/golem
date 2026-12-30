package pipeline

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/formatter"
)

func customToolDocuments(compiled compile.Result, exposure *mcpExposure) ([]catalog.ToolSource, error) {
	if len(compiled.MCPCustom) == 0 {
		return nil, nil
	}
	sdl := exposure.schema.SDL
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "mcp.graphql", Input: sdl})
	if err != nil {
		return nil, err
	}
	sources := make([]catalog.ToolSource, 0, len(compiled.MCPCustom))
	for _, tool := range compiled.MCPCustom {
		source, err := customToolDocument(tool, exposure.compilation, schema, sdl)
		if err != nil {
			return nil, fmt.Errorf("compile custom tool %s from %s:%d: %w", tool.Operation.Name, tool.Span.RelativeFile, tool.Span.StartLine, err)
		}
		sources = append(sources, source)
	}
	return sources, nil
}

func customToolDocument(tool methods.MCPCustomOperation, compilation ir.CompilationIR, schema *ast.Schema, sdl string) (catalog.ToolSource, error) {
	operation := tool.Operation
	root, kind := schema.Query, ast.Query
	if operation.Operation == ir.CustomOperationMutation {
		root, kind = schema.Mutation, ast.Mutation
	}
	if root == nil || root.Fields.ForName(operation.Name) == nil {
		return catalog.ToolSource{}, fmt.Errorf("private schema is missing the %s root", kind)
	}
	definition := root.Fields.ForName(operation.Name)
	field := &ast.Field{Name: operation.Name}
	fixed := &ast.OperationDefinition{Operation: kind, Name: operation.Name, SelectionSet: ast.SelectionSet{field}}
	for _, argument := range definition.Arguments {
		fixed.VariableDefinitions = append(fixed.VariableDefinitions, &ast.VariableDefinition{
			Variable: argument.Name, Type: argument.Type, DefaultValue: argument.DefaultValue,
		})
		field.Arguments = append(field.Arguments, &ast.Argument{Name: argument.Name, Value: &ast.Value{Kind: ast.Variable, Raw: argument.Name}})
	}
	shape := customProjection{schema: schema, listDimensions: make(map[string][]int)}
	result, diagnostics := compile.ResolveMCPCustomProjection(compilation, tool, nil)
	if len(diagnostics) != 0 {
		return catalog.ToolSource{}, fmt.Errorf("%s", diagnostics[0].Message)
	}
	selection, err := shape.selectResult(result, root.Name+"."+operation.Name)
	if err != nil {
		return catalog.ToolSource{}, err
	}
	field.SelectionSet = selection
	var query strings.Builder
	formatter.NewFormatter(&query, formatter.WithIndent("  "), formatter.WithoutDescription()).
		FormatQueryDocument(&ast.QueryDocument{Operations: ast.OperationList{fixed}})
	return catalog.ToolSource{
		Document: catalog.Document{
			SourceName: tool.Span.RelativeFile, Source: query.String(), OperationName: operation.Name,
		},
		NameOverride: tool.NameOverride, Description: tool.Description, SDL: sdl, ListDimensions: shape.listDimensions, Private: true,
	}, nil
}

type customProjection struct {
	listDimensions map[string][]int
	schema         *ast.Schema
}

func (shape *customProjection) selectResult(node compile.MCPCustomProjection, coordinate string) (ast.SelectionSet, error) {
	value := node.Type
	if value.Kind == ir.GraphQLTypeList {
		var bounds []int
		for value.Kind == ir.GraphQLTypeList {
			if value.MaxItems == 0 || value.Element == nil {
				return nil, fmt.Errorf("result field %s requires a declared list bound", coordinate)
			}
			bounds = append(bounds, int(value.MaxItems))
			value = *value.Element
		}
		shape.listDimensions[coordinate] = bounds
	}
	switch value.Kind {
	case ir.GraphQLTypeModel:
		selection := node.Model
		if len(selection) == 0 {
			return nil, fmt.Errorf("result field %s needs a selection for %s", coordinate, value.Name)
		}
		if err := shape.recordModelListBounds(value.Name, selection); err != nil {
			return nil, err
		}
		return selection, nil
	case ir.GraphQLTypeObject:
		selectObject := make(ast.SelectionSet, 0, len(node.Fields))
		for _, field := range node.Fields {
			children, err := shape.selectResult(field, value.Name+"."+field.Name)
			if err != nil {
				return nil, err
			}
			selectObject = append(selectObject, &ast.Field{Name: field.Name, SelectionSet: children})
		}
		return selectObject, nil
	default:
		return nil, nil
	}
}

// recordModelListBounds uses only selection nodes already validated by the
// typed projection compiler, which checks relation take against model limits.
func (shape *customProjection) recordModelListBounds(parent string, selections ast.SelectionSet) error {
	model := shape.schema.Types[parent]
	if model == nil {
		return fmt.Errorf("missing projected model %s", parent)
	}
	for _, selection := range selections {
		field := selection.(*ast.Field)
		definition := model.Fields.ForName(field.Name)
		if definition == nil {
			return fmt.Errorf("missing projected field %s.%s", parent, field.Name)
		}
		if definition.Type.Elem != nil {
			take := field.Arguments.ForName("take")
			if take == nil || take.Value.Kind != ast.IntValue {
				return fmt.Errorf("projected field %s.%s requires a fixed list limit", parent, field.Name)
			}
			limit, err := strconv.Atoi(take.Value.Raw)
			if err != nil || limit <= 0 {
				return fmt.Errorf("projected field %s.%s has an invalid list limit", parent, field.Name)
			}
			coordinate := parent + "." + field.Name
			if existing := shape.listDimensions[coordinate]; len(existing) != 0 {
				limit = max(limit, existing[0])
			}
			shape.listDimensions[coordinate] = []int{limit}
		}
		if len(field.SelectionSet) != 0 {
			if err := shape.recordModelListBounds(definition.Type.Name(), field.SelectionSet); err != nil {
				return err
			}
		}
	}
	return nil
}
