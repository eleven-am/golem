package compile

import (
	"context"
	"strings"
	"testing"

	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

var privateNamedOperation = `
// ReceiptCriteria identifies the receipt to render.
type ReceiptCriteria struct {
	// ReceiptID is the caller-visible receipt identifier.
	ReceiptID string
}

// ReceiptPDF contains the rendered receipt and its metadata.
type ReceiptPDF struct {
	// Payload contains the rendered PDF bytes.
	Payload []byte
	// Metadata describes the generated document.
	Metadata ReceiptMetadata
}

// ReceiptMetadata describes the generated receipt format.
type ReceiptMetadata struct {
	// ContentType is the MIME type of the PDF payload.
	ContentType string
}

type UnusedInput struct { Hidden string }

type ReceiptArgs struct {
	// Criteria selects one receipt for export.
	Criteria ReceiptCriteria
}

// ExportPDF prepares the requested receipt for download.
func ExportPDF(context.Context, *Caller[string], ReceiptArgs) (ReceiptPDF, error) {
	return ReceiptPDF{}, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Input[ReceiptCriteria, *golem.Operations](operations, "ReceiptCriteria")
	golem.Output[ReceiptPDF](operations, "ReceiptPDF")
	golem.Output[ReceiptMetadata](operations, "ReceiptMetadata")
	golem.Input[UnusedInput](operations, "UnusedInput")
	golem.Mutation(operations, "exportPDF", ExportPDF, golem.MCP("", "Render one receipt as PDF"), ` + fixtureMCPMetadata("Export receipt PDF", false) + `)
}
`

func TestMCPPrivateNamedTypesAndDocumentationInKernelMode(t *testing.T) {
	config := Config{Dir: writeSurfaceRetryFixture(t, privateNamedOperation), Pattern: "."}
	normal := requireExposureCompilation(t, config)
	if len(normal.Compilation.Contract.GraphQLTypes) != 0 || len(normal.MCPTypes) != 4 {
		t.Fatalf("public types = %#v; private types = %#v", normal.Compilation.Contract.GraphQLTypes, normal.MCPTypes)
	}
	schema, err := graphqlschema.Build(*normal.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(schema.SDL, "ReceiptPDF") || strings.Contains(schema.SDL, "exportPDF") {
		t.Fatalf("public SDL exposes a private type or root:\n%s", schema.SDL)
	}
	replaceExposureFixtureSource(t, config.Dir, "\tgolem.Providers", "\tgolem.WithoutGraphQL(schema)\n\tgolem.Providers")
	compiled := requireExposureCompilation(t, config)
	if compiled.GraphQL || len(compiled.MCPCustom) != 1 || len(compiled.MCPTypes) != 4 {
		t.Fatalf("kernel compilation lost private execution shapes: GraphQL=%t tools=%#v types=%#v", compiled.GraphQL, compiled.MCPCustom, compiled.MCPTypes)
	}
	if findings := graphqlschema.ValidateDescriptions(MCPDescriptions(compiled, *compiled.Compilation)); len(findings) != 0 {
		t.Fatalf("complete reachable documentation: %#v", findings)
	}

	replaceExposureFixtureSource(t, config.Dir, "// ContentType is the MIME type of the PDF payload.", "// TODO.")
	replaceExposureFixtureSource(t, config.Dir, "// Criteria selects one receipt for export.", "// Criteria.")
	replaceExposureFixtureSource(t, config.Dir, "// ExportPDF prepares the requested receipt for download.", "// ExportPDF.")
	compiled = requireExposureCompilation(t, config)
	findings := graphqlschema.ValidateDescriptions(MCPDescriptions(compiled, *compiled.Compilation))
	if len(findings) != 2 || !strings.Contains(findings[0].Message, "ReceiptMetadata.contentType") ||
		!strings.Contains(findings[1].Message, "MCP.exportPDF(criteria)") {
		t.Fatalf("missing reachable documentation findings = %#v", findings)
	}
	for _, finding := range findings {
		if finding.Code != "P5_SCHEMA_DESCRIPTION" || finding.Primary.StartLine == 0 {
			t.Fatalf("invalid documentation finding: %#v", finding)
		}
	}
}

func TestMCPPrivateNamedTypesCannotReachPublicOperations(t *testing.T) {
	config := Config{Dir: writeSurfaceRetryFixture(t, privateNamedOperation), Pattern: "."}
	replaceExposureFixtureSource(t, config.Dir, `golem.MCP("", "Render one receipt as PDF")`, `golem.ExposeGraphQL(), golem.MCP()`)
	compiled := Compile(context.Background(), config)
	for _, finding := range compiled.Diagnostics {
		if compiled.Compilation == nil && finding.Code == "P5_EXTENSION_ARGUMENT_TYPE" && finding.Primary.StartLine != 0 {
			return
		}
	}
	t.Fatalf("public operation accepted private types: %#v", compiled.Diagnostics)
}

func TestMCPRejectsPlaceholderToolProseEvenWithResolverDocumentation(t *testing.T) {
	config := Config{Dir: writeSurfaceRetryFixture(t, privateNamedOperation), Pattern: "."}
	replaceExposureFixtureSource(t, config.Dir, `golem.MCP("", "Render one receipt as PDF")`, `golem.MCP("", "TODO: describe the export")`)
	compiled := Compile(context.Background(), config)
	for _, finding := range compiled.Diagnostics {
		if finding.Code == "P5_SCHEMA_DESCRIPTION" && strings.Contains(finding.Message, "custom MCP description") && finding.Primary.StartLine != 0 {
			return
		}
	}
	t.Fatalf("placeholder tool prose accepted: %#v", compiled.Diagnostics)
}
