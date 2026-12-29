package schema

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestDescribeRendersGraphQLDescriptions(t *testing.T) {
	const input = `enum State { READY }
type Query {
  status(id: UUID!): State!
}
scalar UUID
`
	const text = "State for \"résumé\".\n\nThe state is public. */"
	document, diagnostics, err := Describe(Document{SDL: input}, []ir.Description{
		{Type: "State", GoName: "State", Text: text},
		{Type: "State", Field: "READY", GoName: "StateReady", Text: "Ready for review."},
		{Type: "Query", Field: "status", GoName: "Status", Text: "Read a record's state."},
		{Type: "Query", Field: "status", Argument: "id", GoName: "ID", Text: "The record to look up."},
	})
	if err != nil || len(diagnostics) != 0 {
		t.Fatalf("Describe: %v, %#v", err, diagnostics)
	}
	graph, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatalf("parse described schema: %v\n%s", err, document.SDL)
	}
	if got := graph.Types["State"].Description; got != text {
		t.Errorf("enum description = %q, want %q", got, text)
	}
	if got := graph.Types["State"].EnumValues[0].Description; got != "Ready for review." {
		t.Errorf("enum member description = %q", got)
	}
	field := graph.Query.Fields.ForName("status")
	if field.Description != "Read a record's state." || field.Arguments.ForName("id").Description != "The record to look up." {
		t.Fatalf("query descriptions are missing: %#v", field)
	}
}

func TestDescribeReportsSourceGapsOnlyForReachableDeclarations(t *testing.T) {
	span := ir.SourceSpan{RelativeFile: "schema/resolvers.go", StartLine: 24}
	_, diagnostics, err := Describe(Document{SDL: "type Query { find: String }"}, []ir.Description{
		{Type: "Query", Field: "find", GoName: "Find", Text: "Find TODO", Span: span},
		{Type: "Private", Field: "name", GoName: "Name"},
	})
	if err != nil || len(diagnostics) != 1 || diagnostics[0].Primary != span || diagnostics[0].Code != "P5_SCHEMA_DESCRIPTION" {
		t.Fatalf("Describe: %v, %#v", err, diagnostics)
	}
}

func TestDescribeDocumentsFrameworkInputs(t *testing.T) {
	const input = `scalar Bytes
enum SortOrder { asc desc }
input StringFilter { equals: String, contains: String, mode: QueryMode }
enum QueryMode { sensitive insensitive }
input NoteWhereInput { all: Boolean, AND: [NoteWhereInput!], title: StringFilter }
input NoteOrderByInput { title: SortOrder }
input StringUpdateOperationsInput @oneOf { set: String }
type BatchPayload { count: Int! }
type Query { find(where: NoteWhereInput, orderBy: NoteOrderByInput): Bytes }
`
	document, diagnostics, err := Describe(Document{SDL: input}, []ir.Description{
		{Type: "NoteWhereInput", Field: "title", GoName: "Title", Text: "The title shown in the inbox."},
	})
	if err != nil || len(diagnostics) != 0 {
		t.Fatalf("Describe: %v, %#v", err, diagnostics)
	}
	graph, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Bytes", "SortOrder", "StringFilter", "QueryMode", "NoteWhereInput", "NoteOrderByInput", "StringUpdateOperationsInput", "BatchPayload"} {
		definition := graph.Types[name]
		if definition.Description == "" {
			t.Errorf("%s is missing a description", name)
		}
		for _, field := range definition.Fields {
			if field.Description == "" {
				t.Errorf("%s.%s is missing a description", name, field.Name)
			}
		}
		for _, member := range definition.EnumValues {
			if member.Description == "" {
				t.Errorf("%s.%s is missing a description", name, member.Name)
			}
		}
	}
	if got := graph.Types["NoteWhereInput"].Fields.ForName("title").Description; got != "The title shown in the inbox." {
		t.Errorf("app source description = %q", got)
	}
}

func TestDescribeDocumentsGeneratedRelationAndSelectorInputs(t *testing.T) {
	const input = `input AuthorWhereInput { all: Boolean }
input AuthorRelationFilter { is: AuthorWhereInput, isNot: AuthorWhereInput }
input AuthorListRelationFilter { some: AuthorWhereInput, every: AuthorWhereInput, none: AuthorWhereInput }
input AuthorEmail_AccountCompoundUniqueInput { email: String!, account: ID! }
input AuthorWhereUniqueInput @oneOf { key: AuthorEmail_AccountCompoundUniqueInput }
input PostAuthorsCreateRelationInput { connect: [AuthorWhereUniqueInput!] }
input PostAuthorsUpdateRelationInput { disconnect: [AuthorWhereUniqueInput!] }
type PostCountOutput { authors: Int }
type Post { _count: PostCountOutput }
type Query { find: Post }
`
	document, diagnostics, err := Describe(Document{SDL: input}, nil)
	if err != nil || len(diagnostics) != 0 {
		t.Fatalf("Describe: %v, %#v", err, diagnostics)
	}
	graph, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"AuthorRelationFilter", "AuthorListRelationFilter", "AuthorEmail_AccountCompoundUniqueInput",
		"AuthorWhereUniqueInput", "PostAuthorsCreateRelationInput", "PostAuthorsUpdateRelationInput", "PostCountOutput", "Post",
	} {
		definition := graph.Types[name]
		if name != "Post" && definition.Description == "" {
			t.Errorf("%s is missing a description", name)
		}
		for _, field := range definition.Fields {
			if field.Description == "" {
				t.Errorf("%s.%s is missing a description", name, field.Name)
			}
		}
	}
	filter := graph.Types["AuthorRelationFilter"].Fields
	if !strings.Contains(filter.ForName("is").Description, "null to match records with no visible related record") ||
		!strings.Contains(filter.ForName("isNot").Description, "null to require a visible related record") {
		t.Fatal("relation descriptions must explain the difference between null and a predicate")
	}
}
