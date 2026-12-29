package schema

import (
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
