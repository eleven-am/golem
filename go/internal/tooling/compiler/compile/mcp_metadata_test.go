package compile

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func fixtureMCPMetadata(title string, readOnly bool) string {
	return fmt.Sprintf(`golem.MCPMetadata(golem.MCPToolMetadata{Title: %q, ReadOnlyHint: %t, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: false})`, title, readOnly)
}

func TestMCPMetadataRequiresEachExplicitToolDeclaration(t *testing.T) {
	for _, test := range []struct {
		name, options, message string
	}{
		{"inherited model without metadata", "golem.MCP()", "findOne"},
		{"omitted boolean", `golem.MCP(golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{Title: "Find note", ReadOnlyHint: true})))`, "explicit"},
		{"blank title", `golem.MCP(golem.MCPConfigure(golem.MCPFindOne, ` + fixtureMCPMetadata("  ", true) + `))`, "nonblank"},
		{"mutation marked read-only", `golem.MCP(golem.MCPOperations(golem.MCPCreate), golem.MCPConfigure(golem.MCPCreate, ` + fixtureMCPMetadata("Create note", true) + `))`, "ReadOnlyHint: false"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.GraphQLOperations(golem.GraphQLFindOne), `+test.options+`))
}
`)
			result := Compile(context.Background(), config)
			for _, diagnostic := range result.Diagnostics {
				if diagnostic.Code == "P14_MCP_METADATA" && diagnostic.Primary.StartLine != 0 && strings.Contains(diagnostic.Message, test.message) {
					return
				}
			}
			t.Fatalf("wanted source-located metadata diagnostic containing %q, got %#v", test.message, result.Diagnostics)
		})
	}
}
