package schema

import (
	"slices"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestGeneratedFindManyExposesKeysetPage(t *testing.T) {
	model, exposed := mcpTestModel("Note", true)
	exposed.Operations = []ir.Operation{ir.OperationFindMany}
	exposed.Limits = ir.LimitContractIR{DefaultPageSize: 10, MaxPageSize: 10}
	compilation := ir.CompilationIR{
		Model:    ir.ModelIR{Models: []ir.ModelDeclIR{model}},
		Contract: ir.ContractIR{FormatVersion: ir.ContractFormatVersion, GraphQLABIVersion: ir.KeysetGraphQLABIVersion, Models: []ir.ModelContractIR{exposed}},
	}
	document, err := Build(compilation)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatal(err)
	}
	root := schema.Query.Fields.ForName(exposed.Roots.FindMany)
	var arguments []string
	for _, argument := range root.Arguments {
		arguments = append(arguments, argument.Name)
	}
	if want := []string{"where", "orderBy", "first", "after"}; !slices.Equal(arguments, want) {
		t.Fatalf("findMany arguments = %v, want %v", arguments, want)
	}
	first := root.Arguments.ForName("first")
	if first.DefaultValue == nil || first.DefaultValue.Raw != "9" {
		t.Fatalf("first default = %v, want 9 with one slot reserved for lookahead", first.DefaultValue)
	}
	if root.Type.Elem != nil || !root.Type.NonNull {
		t.Fatalf("findMany result = %s, want a non-null page object", root.Type)
	}
	fields := schema.Types[root.Type.NamedType].Fields
	items, next := fields.ForName("items"), fields.ForName("next")
	if len(fields) != 2 || items == nil || items.Type.String() != "[Note!]!" || next == nil || next.Type.String() != "String" {
		t.Fatalf("findMany result fields = %v, want items: [Note!]! and next: String", fields)
	}
}

func TestGeneratedListPageTypeRejectsNameCollision(t *testing.T) {
	model, exposed := mcpTestModel("Note", true)
	exposed.Operations = []ir.Operation{ir.OperationFindMany}
	collision, collisionContract := mcpTestModel("NoteListPage", true)
	compilation := ir.CompilationIR{
		Model: ir.ModelIR{Models: []ir.ModelDeclIR{model, collision}},
		Contract: ir.ContractIR{
			FormatVersion: ir.ContractFormatVersion, GraphQLABIVersion: ir.KeysetGraphQLABIVersion,
			Models: []ir.ModelContractIR{exposed, collisionContract},
		},
	}
	_, err := Build(compilation)
	if err == nil || !strings.Contains(err.Error(), "Cannot redeclare type NoteListPage") {
		t.Fatalf("collision error = %v, want the duplicate NoteListPage type diagnostic", err)
	}
}

func TestGeneratedListOrderOmitsValuesWithoutTypedSeek(t *testing.T) {
	model, exposed := mcpTestModel("Note", true)
	exposed.Operations = []ir.Operation{ir.OperationFindMany}
	for index, kind := range []ir.LogicalTypeKind{ir.TypeBytes, ir.TypeJSON} {
		field := model.Fields[0]
		field.ID = ir.FieldID(string(field.ID) + string(kind))
		field.DeclarationOrder += uint32(index + 1)
		scalar := *field.Scalar
		scalar.Type = ir.LogicalTypeIR{Kind: kind}
		field.Scalar = &scalar
		model.Fields = append(model.Fields, field)
		contract := exposed.Fields[0]
		contract.FieldID = field.ID
		contract.GraphQLName = string(kind)
		exposed.Fields = append(exposed.Fields, contract)
	}
	compilation := ir.CompilationIR{
		Model:    ir.ModelIR{Models: []ir.ModelDeclIR{model}},
		Contract: ir.ContractIR{FormatVersion: ir.ContractFormatVersion, GraphQLABIVersion: ir.KeysetGraphQLABIVersion, Models: []ir.ModelContractIR{exposed}},
	}
	document, err := Build(compilation)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatal(err)
	}
	order := schema.Types["NoteOrderByInput"]
	if order == nil || order.Fields.ForName(exposed.Fields[0].GraphQLName) == nil || order.Fields.ForName("bytes") != nil || order.Fields.ForName("json") != nil {
		t.Fatalf("expected only seekable ordering fields, got %v", order)
	}
}
