package pipeline

import (
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

func TestReviewedDocumentWritesIdentifiesFixedFieldsAndRejectsNestedVariables(t *testing.T) {
	const sdl = `
type Query { ready: Boolean! }
type Mutation { updateNote(where: ID!, data: NoteUpdateInput!): Note! }
type Note { id: ID! }
input NoteUpdateInput { title: String, author: AuthorUpdateInput }
input AuthorUpdateInput { name: String }
`
	document := catalog.Document{SourceName: "update.graphql", OperationName: "UpdateNote", Source: `
mutation UpdateNote($id: ID!, $title: String) {
	rename: updateNote(where: $id, data: {title: $title}) { id }
}
`}
	roots := map[string]bool{"updateNote": true}
	got, err := reviewedDocumentWrites(sdl, document, roots)
	if err != nil || !reflect.DeepEqual(got, []string{"rename.data.title"}) {
		t.Fatalf("writable paths = %v, %v", got, err)
	}
	document.Source = `
mutation UpdateNote($id: ID!, $data: NoteUpdateInput!) {
	updateNote(where: $id, data: $data) { id }
}
`
	if _, err := reviewedDocumentWrites(sdl, document, roots); err == nil || !strings.Contains(err.Error(), "NoteUpdateInput.author accepts nested data") {
		t.Fatalf("dynamic nested write diagnostic = %v", err)
	}
}
