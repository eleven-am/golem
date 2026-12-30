package pipeline

import (
	"slices"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestMCPCustomDocumentUsesResultPathSelections(t *testing.T) {
	note := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeModel, Name: "Note"}
	result := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeObject, Name: "NoteResult"}
	resultGo := ir.GoNamedTypeIR{PackagePath: "example.com/notes", Name: "NoteResult"}
	scalar := &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeString}}
	compilation := ir.CompilationIR{
		Model: ir.ModelIR{Models: []ir.ModelDeclIR{{ID: "note", Fields: []ir.FieldIR{
			{ID: "title", Kind: ir.FieldScalar, Scalar: scalar},
			{ID: "body", Kind: ir.FieldScalar, Scalar: scalar},
		}}}},
		Contract: ir.ContractIR{
			Models: []ir.ModelContractIR{{ModelID: "note", GraphQLName: "Note", Fields: []ir.FieldContractIR{
				{FieldID: "title", GraphQLName: "title"},
				{FieldID: "body", GraphQLName: "body"},
			}}},
			GraphQLTypes: []ir.GraphQLTypeDefinitionIR{{Name: result.Name, Kind: result.Kind, Go: resultGo, Fields: []ir.GraphQLObjectFieldIR{
				{GoName: "Primary", Name: "mainNote", Type: note},
				{GoName: "Related", Name: "relatedNotes", Type: ir.GraphQLTypeIR{Kind: ir.GraphQLTypeList, Element: &note, MaxItems: 2}},
				{GoName: "Comment", Name: "comment", Type: ir.GraphQLTypeIR{Kind: ir.GraphQLTypeScalar, Name: "String"}},
			}}},
		},
	}
	const sdl = `type Query { findNotes: NoteResult! }
type NoteResult { mainNote: Note!, relatedNotes: [Note!]!, comment: String! }
type Note { title: String!, body: String! }`
	schema, err := gqlparser.LoadSchema(&ast.Source{Input: sdl})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := customToolDocument(methods.MCPCustomOperation{
		Operation: ir.CustomOperationContractIR{Operation: ir.CustomOperationQuery, Name: "findNotes", Result: result},
		ResultFields: []methods.MCPCustomResultField{
			{Owner: resultGo, GoName: "Primary", Model: &methods.MCPCustomSelection{Model: "note", Fields: []projection.ModelSelection{{Field: "title"}}}},
			{Owner: resultGo, GoName: "Related", Model: &methods.MCPCustomSelection{Model: "note", Fields: []projection.ModelSelection{{Field: "body"}}}},
		},
	}, compilation, schema, sdl)
	if err != nil {
		t.Fatal(err)
	}
	document, queryErrors := gqlparser.LoadQuery(schema, tool.Document.Source)
	if len(queryErrors) != 0 {
		t.Fatal(queryErrors)
	}
	root := document.Operations[0].SelectionSet[0].(*ast.Field)
	var paths []string
	for _, selection := range root.SelectionSet {
		field := selection.(*ast.Field)
		for _, modelSelection := range field.SelectionSet {
			paths = append(paths, field.Name+"."+modelSelection.(*ast.Field).Name)
		}
	}
	if len(root.SelectionSet) != 2 || !slices.Equal(paths, []string{"mainNote.title", "relatedNotes.body"}) ||
		!slices.Equal(tool.ListDimensions["NoteResult.relatedNotes"], []int{2}) {
		t.Fatalf("unexpected fixed document or bounds: %s %v", tool.Document.Source, tool.ListDimensions)
	}
}
