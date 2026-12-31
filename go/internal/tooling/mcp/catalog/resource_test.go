package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddedResourceCatalog(t *testing.T) {
	const schema = `
 type Query {
 "Get the statement."
 statement: Statement!
 }
 "File with an embedded payload."
 type Statement {
 "Download name."
 filename: String!
 "Embedded file."
 resource: Resource!
 }
 "Embedded payload."
 type Resource {
 "File identifier."
 uri: String!
 "File media type."
 mimeType: String!
 "File bytes in base64."
 blob: String!
 }
 `
	doc := Document{OperationName: "GetStatement", SourceName: "statement.graphql",
		Source:       "# Get the PDF.\nquery GetStatement { statement { filename resource { uri mimeType blob } } }",
		FlatResponse: true, EmbeddedResourceMIME: "application/pdf", Metadata: fixtureToolMetadata("Get statement", true)}
	makeCatalog := func(doc Document) DocumentCatalogArtifact {
		t.Helper()
		result, err := BuildDocumentCatalog(schema, []Document{doc}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	original := makeCatalog(doc)
	var published DocumentCatalog
	if err := json.Unmarshal(original.Published, &published); err != nil {
		t.Fatal(err)
	}
	tool := published.Tools[0]
	if tool.EmbeddedResourceMIME != "application/pdf" || tool.FlatRoot != "statement" ||
		!strings.Contains(string(original.Executables[0].Source), "blob") {
		t.Fatalf("embedded resource metadata = %#v", tool)
	}
	if p := tool.OutputSchema["properties"].(map[string]any); len(p) != 1 || p["filename"] == nil {
		t.Fatalf("public output properties = %v", p)
	}
	modified := doc
	modified.EmbeddedResourceMIME = "image/png"
	changes, err := Compare(original.Published, makeCatalog(modified).Published)
	if err != nil || len(changes) != 1 || !changes[0].EmbeddedResourceChanged || !changes[0].RequiresAcceptance() {
		t.Fatalf("resource change = %+v, %v", changes, err)
	}
	for _, bad := range []struct{ name, sdl, source, want string }{
		{"nullable blob", strings.Replace(schema, "blob: String!", "blob: String", 1), doc.Source, "non-null string"},
		{"omitted blob", schema, strings.Replace(doc.Source, "mimeType blob", "mimeType", 1), "non-null string"},
		{"conditional blob", schema, strings.Replace(doc.Source, "mimeType blob", "mimeType blob @skip(if: true)", 1), "non-null string"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			invalid := doc
			invalid.Source = bad.source
			if _, err := BuildDocumentCatalog(bad.sdl, []Document{invalid}, nil, nil); err == nil || !strings.Contains(err.Error(), bad.want) {
				t.Fatalf("invalid resource = %v", err)
			}
		})
	}
}
