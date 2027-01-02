package pipeline

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestModelToolDocumentsBoundListAndRestrictUpdate(t *testing.T) {
	const modelID ir.ModelID = "todo"
	scalar := &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeString}}
	model := ir.ModelDeclIR{ID: modelID, PrimaryKey: &ir.KeyIR{ID: "title-key", Fields: []ir.FieldID{"title"}}, Fields: []ir.FieldIR{{ID: "title", Kind: ir.FieldScalar, Scalar: scalar}, {ID: "body", Kind: ir.FieldScalar, Scalar: scalar}}}
	contract := ir.ModelContractIR{ModelID: modelID, GraphQLName: "Todo", GraphQLPlural: "Todos",
		Roots:     ir.GraphQLRootNamesIR{FindMany: "todos", Update: "updateTodo"},
		Limits:    ir.LimitContractIR{DefaultPageSize: 25, MaxPageSize: 50},
		Selectors: []ir.SelectorContractIR{{KeyID: "title-key", Name: "byTitle", Fields: []ir.FieldID{"title"}}},
		Fields:    []ir.FieldContractIR{{FieldID: "title", GraphQLName: "title"}, {FieldID: "body", GraphQLName: "body"}},
	}
	const sdl = `type Todo { title: String!, body: String }
type TodoListPage { items: [Todo!]!, next: String }
input TodoWhereInput { title: String, AND: [TodoWhereInput!], owner: OwnerRelationFilter }
input OwnerRelationFilter { name: String }
input TodoWhereUniqueInput { byTitle: String }
input TodoUpdateInput { title: String, body: String, owner: OwnerRelationFilter }
type Query { "List visible todos." todos(where: TodoWhereInput, first: Int = 25, after: String): TodoListPage! }
type Mutation { "Update one todo." updateTodo(where: TodoWhereUniqueInput!, data: TodoUpdateInput!): Todo! }`
	exposure := &mcpExposure{compilation: ir.CompilationIR{Model: ir.ModelIR{Models: []ir.ModelDeclIR{model}}, Contract: ir.ContractIR{Models: []ir.ModelContractIR{contract}}}, schema: graphqlschema.Document{SDL: sdl}}
	source := compile.Result{MCPModels: []compile.ModelMCPExposure{{ModelID: modelID,
		Operations:     []ir.Operation{ir.OperationFindMany, ir.OperationUpdate},
		Configurations: []methods.MCPOperationConfiguration{{Operation: ir.OperationFindMany, MaxItems: 10}},
		Inputs:         []compile.ModelMCPInput{{Operation: ir.OperationUpdate, UpdateFields: []ir.FieldID{"title"}}},
	}}}
	tools, err := modelToolDocuments(source, exposure)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %#v", tools)
	}
	list, update := tools[0], tools[1]
	if list.Document.OperationName != "list_todos" || list.MaxItems != 10 || list.ListBounds["TodoListPage.items"] != 10 || !strings.Contains(list.Document.Source, "Int! = 10") {
		t.Fatalf("list = %#v", list)
	}
	if list.Page != nil || !list.Document.FlatResponse || !strings.Contains(list.Document.Source, "after: $after") {
		t.Fatalf("list page = %#v, source = %s", list.Page, list.Document.Source)
	}
	if update.Document.OperationName != "update_todo" || len(update.WritableFields) != 1 || update.WritableFields[0] != "data.title" {
		t.Fatalf("update = %#v", update)
	}
	for _, tool := range tools {
		if _, err := catalog.CompileDocument(tool.SDL, tool.Document, tool.ListBounds); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name        string
		configured  uint32
		pageMaximum uint32
		invalid     bool
	}{
		{name: "one item", configured: 1, pageMaximum: 1},
		{name: "default", pageMaximum: 49},
		{name: "model ceiling", configured: 49, pageMaximum: 49},
		{name: "exceeds reserved ceiling", configured: 50, invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			decl := source.MCPModels[0]
			decl.Configurations = []methods.MCPOperationConfiguration{{Operation: ir.OperationFindMany, MaxItems: test.configured}}
			tool, err := modelToolDocument(exposure, model, contract, decl, ir.OperationFindMany)
			if test.invalid {
				if err == nil || !strings.Contains(err.Error(), "invalid first limit") {
					t.Fatalf("expected invalid first limit, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tool.Page != nil || tool.MaxItems != test.pageMaximum || tool.ListBounds["TodoListPage.items"] != int(tool.MaxItems) {
				t.Fatalf("generated page = %+v, output bound = %d, want %d items with the server owning lookahead", tool.Page, tool.MaxItems, test.pageMaximum)
			}
		})
	}
}

func TestModelToolDocumentsBindEmptyCreateData(t *testing.T) {
	const id ir.ModelID = "note"
	model := ir.ModelDeclIR{ID: id, Fields: []ir.FieldIR{
		{ID: "title", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeString}, Nullable: true}},
	}}
	contract := ir.ModelContractIR{ModelID: id, GraphQLName: "Note", Roots: ir.GraphQLRootNamesIR{Create: "createNote"},
		Fields: []ir.FieldContractIR{{FieldID: "title", GraphQLName: "title"}}}
	const sdl = `type Query { ready: Boolean }
type Note { title: String }
input NoteCreateInput { title: String }
type Mutation { "Create a default note." createNote(data: NoteCreateInput!): Note! }`
	exposure := &mcpExposure{compilation: ir.CompilationIR{
		Model: ir.ModelIR{Models: []ir.ModelDeclIR{model}}, Contract: ir.ContractIR{Models: []ir.ModelContractIR{contract}},
	}, schema: graphqlschema.Document{SDL: sdl}}
	decl := compile.ModelMCPExposure{ModelID: id, Operations: []ir.Operation{ir.OperationCreate},
		Inputs: []compile.ModelMCPInput{{Operation: ir.OperationCreate, CreateFields: []ir.FieldID{}}}}
	input := compile.Result{MCPModels: []compile.ModelMCPExposure{decl}}
	tools, err := modelToolDocuments(input, exposure)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools = %#v", tools)
	}
	tool := tools[0]
	parsed, err := parser.ParseQuery(&ast.Source{Input: tool.Document.Source})
	if err != nil {
		t.Fatal(err)
	}
	fixed := parsed.Operations[0]
	data := fixed.SelectionSet[0].(*ast.Field).Arguments.ForName("data")
	if len(tool.WritableFields) != 0 || len(fixed.VariableDefinitions) != 0 || data == nil || data.Value.Kind != ast.ObjectValue || len(data.Value.Children) != 0 {
		t.Fatalf("expected literal empty data and no writable fields: %#v", tool)
	}
	if _, err := catalog.CompileDocument(tool.SDL, tool.Document, tool.ListBounds); err != nil {
		t.Fatal(err)
	}

	exposure.schema.SDL = strings.Replace(sdl, "input NoteCreateInput { title: String }", "input NoteCreateInput { title: String! }", 1)
	if _, err := modelToolDocuments(input, exposure); err == nil || !strings.Contains(err.Error(), "required write field data.title is not tool-writable") {
		t.Fatalf("required input diagnostic = %v", err)
	}
}

func TestGeneratedMCPListsUseGraphQLKeysetEnvelope(t *testing.T) {
	const id ir.ModelID = "note"
	model := ir.ModelDeclIR{ID: id, Fields: []ir.FieldIR{
		{ID: "title", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeString}}},
	}}
	contract := ir.ModelContractIR{
		ModelID: id, GraphQLName: "Note", GraphQLPlural: "Notes",
		Roots: ir.GraphQLRootNamesIR{FindMany: "notes"}, Limits: ir.LimitContractIR{DefaultPageSize: 10, MaxPageSize: 10},
		Fields: []ir.FieldContractIR{{FieldID: "title", GraphQLName: "title"}},
	}
	exposure := &mcpExposure{
		compilation: ir.CompilationIR{Model: ir.ModelIR{Models: []ir.ModelDeclIR{model}}, Contract: ir.ContractIR{
			GraphQLABIVersion: ir.KeysetGraphQLABIVersion, Models: []ir.ModelContractIR{contract},
		}},
		schema: graphqlschema.Document{SDL: `
			type Note { title: String! }
			type NoteListPage { items: [Note!]! next: String }
			type Query { "List visible notes." notes(first: Int = 9, after: String): NoteListPage! }
		`},
	}
	source, err := modelToolDocument(exposure, model, contract, compile.ModelMCPExposure{}, ir.OperationFindMany)
	if err != nil {
		t.Fatal(err)
	}
	if source.Page != nil || !source.Document.FlatResponse || source.ListBounds["NoteListPage.items"] != 9 ||
		!strings.Contains(source.Document.Source, "first: $first") || !strings.Contains(source.Document.Source, "after: $after") ||
		strings.Contains(source.Document.Source, "cursor") || !strings.Contains(source.Document.Source, "next") {
		t.Fatalf("generated keyset document = %+v", source)
	}
	compiled, err := catalog.CompileDocument(source.SDL, source.Document, source.ListBounds)
	if err != nil {
		t.Fatal(err)
	}
	if compiled.FlatRoot != "notes" {
		t.Fatalf("flat root = %q", compiled.FlatRoot)
	}
}
