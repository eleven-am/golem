package pipeline

import (
	"strings"
	"testing"
)

func TestRegisteredMCPEmbeddedResourceCompiles(t *testing.T) {
	fixture := newKernelModeFixture(t)
	const declarations = `
 // PDFView carries the metadata and the resource for a statement.
 type PDFView struct {
  // Filename names the document.
  Filename string
  // Resource contains the PDF bytes.
  Resource PDFResource
 }

 // PDFResource carries one embedded document.
 type PDFResource struct {
  // URI identifies the document.
  URI string
  // MimeType identifies the media type.
  MimeType string
  // Blob is the base64 encoding of the document.
  Blob string
 }

 type PDFArgs struct {}

 // Statement returns the caller's PDF statement.
 func Statement(context.Context, *Caller[Principal], PDFArgs) (PDFView, error) {
  return PDFView{}, nil
 }

 func DefineOperations(operations *golem.Operations) {
  golem.MCPDocument(operations, "tools/statement.graphql", "GetStatement", golem.MCPDocumentOptions(
   golem.MCPMetadata(golem.MCPToolMetadata{Title:"Statement", ReadOnlyHint:true, DestructiveHint:false, IdempotentHint:true, OpenWorldHint:false}),
   golem.MCPFlatResponse(), golem.MCPEmbeddedResource("application/pdf"),
  ))
 }
 `
	source := strings.NewReplacer(
		"DECLARATION", "",
		"golem.Mutation(graphql, \"archiveNotes\", ArchiveNotes)", `
  golem.Output[PDFView](graphql, "PDFView")
  golem.Output[PDFResource](graphql, "PDFResource")
  golem.Query(graphql, "statement", Statement)`,
	).Replace(kernelModeSchema) + declarations
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", source)
	writePipelineAcceptanceFile(t, fixture.root, "tools/statement.graphql",
		"# Fetch the caller's PDF.\nquery GetStatement { statement { filename resource { uri mimeType blob } } }\n")
	published := readCatalogFixture(t, t.Context(), fixture.request(nil))
	if len(published.Tools) != 1 {
		t.Fatalf("catalog: %#v", published.Tools)
	}
	tool := published.Tools[0]
	if props := tool.OutputSchema["properties"].(map[string]any); len(props) != 1 || props["filename"] == nil ||
		tool.EmbeddedResourceMIME != "application/pdf" || tool.FlatRoot != "statement" {
		t.Fatalf("tool = %#v", tool)
	}
}
