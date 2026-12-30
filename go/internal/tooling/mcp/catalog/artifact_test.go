package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const artifactSDL = `
type Query { "Find an article by its identifier." article("The stable article identifier." id: Int!): Article }
type Mutation { "Mark the supplied article." mark("The stable article identifier." id: Int!): Article }
"A stored editorial entry."
type Article { "The stable article identifier." id: Int! "The displayed headline." title: String }
`

func fixtureToolMetadata(title string, readOnly bool) *ToolMetadata {
	return &ToolMetadata{Title: title, Annotations: ToolAnnotations{
		ReadOnlyHint: &readOnly, DestructiveHint: new(bool), IdempotentHint: new(bool), OpenWorldHint: new(bool),
	}}
}

func TestBuildDocumentCatalogPublishesDeterministicMetadataAndFreezesSelectedWork(t *testing.T) {
	docs := []Document{
		{
			Metadata: fixtureToolMetadata("Read article", true), SourceName: "tools/read.graphql", OperationName: "ReadArticle",
			Source: `
# Read an article and its heading.
query ReadArticle($id: Int!) { article(id: $id) { ...ArticleLabel } }
query HiddenOperation { article(id: 99) { id } }
fragment ArticleLabel on Article { ...Identifier heading: title }
fragment Identifier on Article { id }
`,
		},
		{
			Metadata: fixtureToolMetadata("Mark article", false), SourceName: "tools/mark.graphql", OperationName: "MarkArticle", Description: "Mark the supplied article.",
			Source: `# Superseded comment.
mutation MarkArticle($id: Int!) { mark(id: $id) { id } }`,
		},
	}
	reserved := []NameCandidate{{Operation: "ReservedName", Source: "generated"}}
	first, err := BuildDocumentCatalog(artifactSDL, docs, reserved, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildDocumentCatalog(artifactSDL, []Document{docs[1], docs[0]}, reserved, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Published, second.Published) || !reflect.DeepEqual(first.Executables, second.Executables) {
		t.Fatal("document registration order changed catalog artifacts")
	}

	var metadata DocumentCatalog
	if err := json.Unmarshal(first.Published, &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.FormatVersion != DocumentCatalogFormatVersion || len(metadata.Tools) != 2 || len(first.Executables) != 2 {
		t.Fatalf("unexpected catalog metadata or executions: %+v", metadata)
	}
	mark, read := metadata.Tools[0], metadata.Tools[1]
	if mark.Name != "mark_article" || mark.Operation != "mutation" || mark.Description != docs[1].Description || mark.Title != "Mark article" || mark.Annotations.ReadOnlyHint == nil || *mark.Annotations.ReadOnlyHint {
		t.Errorf("mark tool = %+v", mark)
	}
	if read.Name != "read_article" || read.Operation != "query" || read.Description != "Read an article and its heading." || read.Title != "Read article" || read.Annotations.OpenWorldHint == nil || *read.Annotations.OpenWorldHint {
		t.Errorf("read tool = %+v", read)
	}
	if !strings.HasPrefix(read.OperationDigest, "sha256:") || read.OperationDigest == mark.OperationDigest || read.InputSchema == nil || read.OutputSchema == nil {
		t.Errorf("read schema or digest missing: %+v", read)
	}
	if bytes.Contains(first.Published, []byte("tools/read.graphql")) || bytes.Contains(first.Published, []byte("query ReadArticle")) ||
		bytes.Contains(first.Published, []byte("HiddenOperation")) || bytes.Contains(first.Published, []byte("reserved_name")) {
		t.Errorf("catalog includes provenance, executable text or reserved entry: %s", first.Published)
	}
	source := first.Executables[1].Source
	if strings.Contains(source, "HiddenOperation") || strings.Contains(source, "Read an article") {
		t.Errorf("fixed executable contains unrelated content: %s", source)
	}
	frozen, err := CompileDocument(artifactSDL, Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "fixed", Source: source, OperationName: "ReadArticle"}, nil)
	if err != nil {
		t.Fatalf("revalidate fixed document: %v", err)
	}
	original, err := CompileDocument(artifactSDL, docs[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(frozen.InputSchema, original.InputSchema) || !reflect.DeepEqual(frozen.OutputSchema, original.OutputSchema) {
		t.Fatal("freezing the named operation changed its argument or success schema")
	}
}

func TestBuildDocumentCatalogDigestSeparatesExecutionFromProse(t *testing.T) {
	base := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "tools/article.graphql", OperationName: "Read", Source: `
# First description.
query Read { article(id: 1) { id } }
query Unused { article(id: 2) { title } }
`}
	reformatted := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "renamed.graphql", OperationName: "Read", Source: `
query Unused { article(id: 50) { title } }

# Revised description.
query Read {   article( id: 1 ){ id }   }
`}
	changed := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "renamed.graphql", OperationName: "Read", Source: `
# Revised description.
query Read { article(id: 2) { id } }
`}
	compile := func(doc Document) DocumentCatalogEntry {
		t.Helper()
		value, err := BuildDocumentCatalog(artifactSDL, []Document{doc}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var decoded DocumentCatalog
		if err := json.Unmarshal(value.Published, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded.Tools[0]
	}
	initial, moved, executableEdit := compile(base), compile(reformatted), compile(changed)
	if initial.Name != moved.Name || initial.Name != executableEdit.Name ||
		initial.OperationDigest != moved.OperationDigest || initial.Description == moved.Description ||
		moved.OperationDigest == executableEdit.OperationDigest {
		t.Fatalf("unexpected tool identities: initial=%+v moved=%+v edited=%+v", initial, moved, executableEdit)
	}
	if !reflect.DeepEqual(moved.InputSchema, executableEdit.InputSchema) || !reflect.DeepEqual(moved.OutputSchema, executableEdit.OutputSchema) {
		t.Fatal("fixed argument edit changed advertised input or output shape")
	}
}

func TestBuildDocumentCatalogRequiresDescriptionAndChecksGlobalNames(t *testing.T) {
	doc := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "tools/example.graphql", OperationName: "ReadArticle", Source: `query ReadArticle { article(id: 1) { id } alternate: article(id: 2) { title } }`}
	artifact, err := BuildDocumentCatalog(artifactSDL, []Document{doc}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "requires an authored description") || len(artifact.Published) != 0 || len(artifact.Executables) != 0 {
		t.Fatalf("undescribed catalog = %+v, %v", artifact, err)
	}
	doc.Description = "Read an article."
	artifact, err = BuildDocumentCatalog(artifactSDL, []Document{doc}, []NameCandidate{
		{Operation: "Other", NameOverride: "read_article", Source: "schema/custom.go:12"},
	}, nil)
	var collision *NameCollision
	if !errors.As(err, &collision) || collision.Name != "read_article" || len(collision.Candidates) != 2 ||
		len(artifact.Published) != 0 || len(artifact.Executables) != 0 {
		t.Fatalf("colliding catalog = %+v, %v", artifact, err)
	}
	for _, source := range []string{doc.SourceName, "schema/custom.go:12"} {
		if !strings.Contains(err.Error(), source) {
			t.Errorf("collision is missing source %q: %v", source, err)
		}
	}
}

func TestCatalogRequiresMetadataForReviewedDocuments(t *testing.T) {
	document := Document{
		SourceName: "tools/mark.graphql", OperationName: "MarkArticle",
		Description: "Mark the supplied article.",
		Source:      `mutation MarkArticle { mark(id: 1) { id } }`,
	}
	for _, test := range []struct {
		name, message string
		metadata      *ToolMetadata
	}{
		{"missing metadata", "nonblank Title", nil},
		{"missing hints", "requires explicit", &ToolMetadata{Title: "Mark Article"}},
		{"read-only mutation", "ReadOnlyHint: false", fixtureToolMetadata("Mark Article", true)},
	} {
		t.Run(test.name, func(t *testing.T) {
			document.Metadata = test.metadata
			_, err := BuildDocumentCatalog(artifactSDL, []Document{document}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("catalog error = %v, want %q", err, test.message)
			}
		})
	}
}
