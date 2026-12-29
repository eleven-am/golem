package codegen

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestMCPPublicExecutorReceivesAuthoritativeDataIncarnationBundle(t *testing.T) {
	const appPath = "example.test/app"
	source, err := EmitMCP(MCPRequest{
		PackageName: "app", AppImportPath: appPath, PublicGraphQL: true,
		Actor: ir.GoNamedTypeIR{PackagePath: appPath, Name: "Actor"},
		Public: &MCPExecutionView{
			SDL: "type Query { ready: Boolean }",
			Compilation: ir.CompilationIR{Contract: ir.ContractIR{
				DataIncarnation: &ir.DataIncarnationContractIR{},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, binding := range []string{
		"config.Bundle = bundle",
		"DataIncarnationSource: app.runtime",
		"AuthenticatePrincipal: app.golemGeneratedMCPPublicAuthenticatePrincipal",
	} {
		if !strings.Contains(string(source), binding) {
			t.Errorf("generated MCP public executor is missing %q", binding)
		}
	}
}
