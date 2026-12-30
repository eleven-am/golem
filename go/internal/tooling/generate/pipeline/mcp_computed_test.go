package pipeline

import (
	"slices"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestMCPComputedDocumentUsesDeclaredListDimensions(t *testing.T) {
	note := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeModel, Name: "Note"}
	resultGo := ir.GoNamedTypeIR{PackagePath: "example.com/notes", Name: "Score"}
	score := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeObject, Name: "Score"}
	number := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeScalar, Name: "Int"}
	samples := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeList, Element: &number, MaxItems: 7}
	row := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeList, Element: &score, MaxItems: 3}
	matrix := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeList, Element: &row, MaxItems: 5}
	compilation := ir.CompilationIR{
		Model: ir.ModelIR{Models: []ir.ModelDeclIR{{ID: "note"}}},
		Contract: ir.ContractIR{
			Models: []ir.ModelContractIR{{ModelID: "note", GraphQLName: "Note", Computed: []ir.ComputedFieldContractIR{
				{Name: "scores", Result: matrix},
			}}},
			GraphQLTypes: []ir.GraphQLTypeDefinitionIR{{Name: score.Name, Kind: score.Kind, Go: resultGo, Fields: []ir.GraphQLObjectFieldIR{
				{GoName: "Samples", Name: "samples", Type: samples},
			}}},
		},
	}
	const sdl = `type Query { findNote: Note! }
type Note { scores(force: Boolean): [[Score!]!]! }
type Score { samples: [Int!]!, hidden: String! }`
	source := &ast.Source{Input: sdl}
	schema, err := gqlparser.LoadSchema(source)
	if err != nil {
		t.Fatal(err)
	}
	selected := []projection.ModelSelection{{Computed: &projection.ComputedSelection{
		Name: "scores", Fields: []projection.ResultField{{Owner: resultGo, GoName: "Samples"}},
		Arguments: ast.ArgumentList{&ast.Argument{Name: "force", Value: &ast.Value{Kind: ast.BooleanValue, Raw: "false"}}},
	}}}
	tool, err := customToolDocument(methods.MCPCustomOperation{
		Operation:  ir.CustomOperationContractIR{Operation: ir.CustomOperationQuery, Name: "findNote", Result: note},
		Selections: []methods.MCPCustomSelection{{Model: "note", Fields: selected}},
	}, compilation, schema, sdl)
	if err != nil {
		t.Fatal(err)
	}
	document, queryErrors := gqlparser.LoadQuery(schema, tool.Document.Source)
	if len(queryErrors) != 0 {
		t.Fatal(queryErrors)
	}
	computed := document.Operations[0].SelectionSet[0].(*ast.Field).SelectionSet[0].(*ast.Field)
	if computed.Name != "scores" || computed.Arguments.ForName("force").Value.Raw != "false" ||
		len(computed.SelectionSet) != 1 || computed.SelectionSet[0].(*ast.Field).Name != "samples" {
		t.Fatalf("unexpected fixed document: %s", tool.Document.Source)
	}
	if !slices.Equal(tool.ListDimensions["Note.scores"], []int{5, 3}) ||
		!slices.Equal(tool.ListDimensions["Score.samples"], []int{7}) {
		t.Fatalf("custom document list dimensions = %v", tool.ListDimensions)
	}
	schemaDocument, err := parser.ParseSchema(source)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := projection.CompileModelProjection(compilation, "note", selected, nil)
	if err != nil {
		t.Fatal(err)
	}
	bounds, dimensions := map[string]int{}, map[string][]int{}
	if err := modelSelectionBounds(schemaDocument, "Note", selection, bounds, dimensions, declaredProjectionListDimensions(compilation)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dimensions["Note.scores"], []int{5, 3}) || !slices.Equal(dimensions["Score.samples"], []int{7}) || len(bounds) != 0 {
		t.Fatalf("model document list dimensions = %v, relation bounds = %v", dimensions, bounds)
	}
}
