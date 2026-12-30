package compile

import (
	"context"
	"testing"
)

func TestMCPDocumentRegistrationKeepsPublicFingerprint(t *testing.T) {
	const public = `func DefineGraphQL(schema *golem.GraphQLSchema) {
	golem.Query(schema, "operatorHealth", OperatorHealth)
}`
	registered := public + `
func DefineOperations(operations *golem.Operations) {
	golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", golem.MCPDocumentOptions(` + fixtureMCPMetadata("Check operator health", true) + `, golem.MCPFlatResponse(), golem.MCPReadComplexity(4_000_000), golem.MCPJSONWire(), golem.MCPIntegerRange("take", 1, 100)))
}`
	config := Config{Dir: writeSurfaceRetryFixture(t, customOperationTransportResolvers+public), Pattern: "."}
	baseline := requireExposureCompilation(t, config)
	replaceExposureFixtureSource(t, config.Dir, public, registered)
	compiled := requireExposureCompilation(t, config)
	if compiled.ModelFingerprint != baseline.ModelFingerprint || compiled.ContractFingerprint != baseline.ContractFingerprint {
		t.Fatal("document registration changed the public schema identity")
	}
	if len(compiled.MCPDocuments) != 1 {
		t.Fatalf("document registrations = %#v", compiled.MCPDocuments)
	}
	document := compiled.MCPDocuments[0]
	if document.Path != "tools/current.graphql" || document.OperationName != "OperatorHealth" || document.Span.StartLine == 0 || !document.FlatResponse || document.ReadComplexity != 4_000_000 || !document.JSONWire || document.IntegerRanges["take"].Minimum != 1 || document.IntegerRanges["take"].Maximum != 100 {
		t.Fatalf("document registration = %#v", document)
	}
}

func TestMCPDocumentRegistrationRejectsInvalidDeclarations(t *testing.T) {
	for _, test := range []struct{ name, source, code string }{
		{"nonconstant path", `golem.MCPDocument(operations, operationPath, "OperatorHealth", ` + fixtureMCPMetadata("Check operator health", true) + `)`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"swapped path and name", `golem.MCPDocument(operations, "OperatorHealth", "tools/current.graphql", ` + fixtureMCPMetadata("Check operator health", true) + `)`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"zero complexity", `golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", golem.MCPDocumentOptions(` + fixtureMCPMetadata("Check operator health", true) + `, golem.MCPReadComplexity(0)))`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"excessive complexity", `golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", golem.MCPDocumentOptions(` + fixtureMCPMetadata("Check operator health", true) + `, golem.MCPReadComplexity(5_000_001)))`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"nonconstant complexity", `golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", golem.MCPDocumentOptions(` + fixtureMCPMetadata("Check operator health", true) + `, golem.MCPReadComplexity(readBudget)))`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"unordered integer range", `golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", golem.MCPDocumentOptions(` + fixtureMCPMetadata("Check operator health", true) + `, golem.MCPJSONWire(), golem.MCPIntegerRange("take", 100, 1)))`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"duplicate option", `golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", golem.MCPDocumentOptions(` + fixtureMCPMetadata("Check operator health", true) + `, golem.MCPFlatResponse(), golem.MCPFlatResponse()))`, "P14_MCP_DOCUMENT_REGISTRATION"},
		{"duplicate", `golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", ` + fixtureMCPMetadata("Check operator health", true) + `)
golem.MCPDocument(operations, "tools/current.graphql", "OperatorHealth", ` + fixtureMCPMetadata("Check operator health", true) + `)`, "P14_MCP_DOCUMENT_DUPLICATE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := "var operationPath = \"tools/current.graphql\"\nvar readBudget uint32 = 200000\n" +
				"func DefineOperations(operations *golem.Operations) {\n" + test.source + "\n}\n"
			config := Config{Dir: writeSurfaceRetryFixture(t, source), Pattern: "."}
			result := Compile(context.Background(), config)
			for _, diagnostic := range result.Diagnostics {
				if result.Compilation == nil && diagnostic.Code == test.code && diagnostic.Primary.StartLine != 0 {
					return
				}
			}
			t.Fatalf("wanted source-located %s, got %#v", test.code, result.Diagnostics)
		})
	}
}
