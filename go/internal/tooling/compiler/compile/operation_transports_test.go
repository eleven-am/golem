package compile

import (
	"context"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

const customOperationTransportResolvers = `
type NoOperationArgs struct{}

// OperatorHealth reports whether the operator console can respond.
func OperatorHealth(context.Context, *Caller[string], NoOperationArgs) (bool, error) {
	return true, nil
}

// ExportPDF renders a receipt for the authenticated requester.
func ExportPDF(context.Context, *Caller[string], NoOperationArgs) ([]byte, error) {
	return nil, nil
}
`

func TestCustomOperationTransportsKeepPrivateMutationOutOfPublicContract(t *testing.T) {
	const legacy = `func DefineGraphQL(schema *golem.GraphQLSchema) {
	golem.Query(schema, "operatorHealth", OperatorHealth)
}`
	operations := `func DefineOperations(operations *golem.Operations) {
	golem.Query(operations, "operatorHealth", OperatorHealth, golem.ExposeGraphQL(), golem.MCP(), ` + fixtureMCPMetadata("Check operator health", true) + `)
	golem.Mutation(operations, "exportPDF", ExportPDF, golem.MCP("export_receipt", "Render one receipt as PDF"), ` + fixtureMCPMetadata("Export receipt PDF", false) + `)
}`
	config := Config{Dir: writeSurfaceRetryFixture(t, customOperationTransportResolvers+legacy), Pattern: "."}
	baseline := requireExposureCompilation(t, config)
	replaceExposureFixtureSource(t, config.Dir, legacy, operations)
	compiled := requireExposureCompilation(t, config)
	if baseline.ContractFingerprint != compiled.ContractFingerprint {
		t.Fatalf("MCP registration changed the public fingerprint from %v to %v", baseline.ContractFingerprint, compiled.ContractFingerprint)
	}
	public := compiled.Compilation.Contract.CustomOperations
	if len(public) != 1 || public[0].Name != "operatorHealth" {
		t.Fatalf("public operations = %#v", public)
	}
	if len(compiled.MCPCustom) != 2 {
		t.Fatalf("MCP operations = %#v", compiled.MCPCustom)
	}
	for _, tool := range compiled.MCPCustom {
		switch tool.Operation.Name {
		case "operatorHealth":
			if tool.Operation.ExtensionID != public[0].ExtensionID || tool.NameOverride != "" || !strings.Contains(tool.Description, "operator console") {
				t.Errorf("shared query = %#v", tool)
			}
		case "exportPDF":
			if tool.Operation.Operation != ir.CustomOperationMutation || tool.Operation.ExtensionID == "" || tool.NameOverride != "export_receipt" || tool.Description != "Render one receipt as PDF" {
				t.Errorf("private PDF mutation = %#v", tool)
			}
		default:
			t.Errorf("unexpected MCP tool = %#v", tool)
		}
	}
	schema, err := graphqlschema.Build(*compiled.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(schema.SDL, "exportPDF") || strings.Contains(schema.SDL, "export_receipt") {
		t.Fatalf("public SDL exposes private mutation:\n%s", schema.SDL)
	}
}

func TestCustomOperationTransportDiagnostics(t *testing.T) {
	for _, test := range []struct{ name, declaration, code string }{
		{"missing", `golem.Query(operations, "operatorHealth", OperatorHealth)`, "P14_CUSTOM_TRANSPORT_REQUIRED"},
		{"duplicate", `golem.Query(operations, "operatorHealth", OperatorHealth, golem.MCP(), golem.MCP())`, "P14_CUSTOM_TRANSPORT_DUPLICATE"},
		{"nonconstant override", `golem.Query(operations, "operatorHealth", OperatorHealth, golem.MCP(OperatorHealth), ` + fixtureMCPMetadata("Check operator health", true) + `)`, "P14_CUSTOM_MCP_OPTIONS"},
		{"duplicate tool name", `golem.Query(operations, "operatorHealth", OperatorHealth, golem.MCP(), ` + fixtureMCPMetadata("Check operator health", true) + `)
	golem.Mutation(operations, "exportPDF", ExportPDF, golem.MCP("operator_health"), ` + fixtureMCPMetadata("Export receipt PDF", false) + `)`, "P14_CUSTOM_MCP_NAME_DUPLICATE"},
		{"duplicate legacy root", `golem.Query(operations, "operatorHealth", OperatorHealth, golem.ExposeGraphQL())`, "P1_ID_DUPLICATE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			declarations := customOperationTransportResolvers + "\nfunc DefineOperations(operations *golem.Operations) {\n" + test.declaration + "\n}\n"
			if test.code == "P1_ID_DUPLICATE" {
				declarations += `func DefineGraphQL(schema *golem.GraphQLSchema) { golem.Query(schema, "operatorHealth", OperatorHealth) }`
			}
			config := Config{Dir: writeSurfaceRetryFixture(t, declarations), Pattern: "."}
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
