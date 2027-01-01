package compile

import (
	"strings"
	"testing"

	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

func TestPrivateMCPTypesCoexistWithPublicPage(t *testing.T) {
	source := privateNamedOperation + `
type FeedItem struct { Label string }
type FeedArgs struct{}
func Feed(context.Context, *Caller[string], golem.PageRequest[FeedArgs]) (golem.PageBatch[FeedItem], error) {
 return golem.PageBatch[FeedItem]{}, nil
}
func DefineGraphQL(schema *golem.GraphQLSchema) {
 golem.Output[FeedItem](schema, "FeedItem")
 golem.PageQuery(schema, "feed", Feed, golem.PageLimits(10, 20, 20), golem.PageRevision("v1"))
}
`
	config := Config{Dir: writeSurfaceRetryFixture(t, source), Pattern: "."}
	replaceExposureFixtureSource(t, config.Dir, "\tgolem.Providers", "\tgolem.WithDataIncarnation(schema)\n\tgolem.Providers")
	compiled := requireExposureCompilation(t, config)
	schema, err := graphqlschema.Build(*compiled.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(schema.SDL, "feed(") || strings.Contains(schema.SDL, "ReceiptPDF") || strings.Contains(schema.SDL, "exportPDF") {
		t.Fatalf("unexpected public SDL:\n%s", schema.SDL)
	}
}

func TestPrivateMCPQueryAcceptsEmbeddedResource(t *testing.T) {
	source := strings.Replace(privateNamedOperation, "golem.Mutation(", "golem.Query(", 1)
	source = strings.Replace(source, `golem.MCP("", "Render one receipt as PDF")`, `golem.MCP("", "Render one receipt as PDF", golem.MCPFlatResponse(), golem.MCPEmbeddedResource("application/pdf"))`, 1)
	source = strings.Replace(source, fixtureMCPMetadata("Export receipt PDF", false), fixtureMCPMetadata("Export receipt PDF", true), 1)
	compiled := requireExposureCompilation(t, Config{Dir: writeSurfaceRetryFixture(t, source), Pattern: "."})
	if len(compiled.MCPCustom) != 1 {
		t.Fatalf("custom tools = %d, want 1", len(compiled.MCPCustom))
	}
}

func TestPrivateMCPPageAndInvalidationDeclarationsAreRefused(t *testing.T) {
	for _, tc := range []struct{ name, declaration, code, message string }{
		{"page", `golem.PageQuery((*golem.GraphQLSchema)(nil), "feed", ExportPDF)`, "P14_CUSTOM_GRAPHQL_OPTION", "PageQuery requires DefineGraphQL"},
		{"invalidation", `golem.Query(operations, "exportPDF", ExportPDF, golem.MCP(), ` + fixtureMCPMetadata("Export receipt PDF", true) + `, golem.InvalidateRows[Note]("change", nil, Notes.ID))`, "P14_CUSTOM_GRAPHQL_OPTION", "invalidation options require ExposeGraphQL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(privateNamedOperation, `golem.Mutation(operations, "exportPDF", ExportPDF, golem.MCP("", "Render one receipt as PDF"), `+fixtureMCPMetadata("Export receipt PDF", false)+`)`, tc.declaration, 1)
			compiled := Compile(t.Context(), Config{Dir: writeSurfaceRetryFixture(t, source), Pattern: "."})
			for _, d := range compiled.Diagnostics {
				if compiled.Compilation == nil && d.Code == tc.code && d.Message == tc.message && d.Primary.StartLine != 0 {
					return
				}
			}
			t.Fatalf("compiler diagnostics = %+v, want %s: %s", compiled.Diagnostics, tc.code, tc.message)
		})
	}
}
