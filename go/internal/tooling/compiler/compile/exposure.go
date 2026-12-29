package compile

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
)

// ModelMCPExposure is the normalized operation set for the future MCP catalog.
// It stays outside the persisted model and the public contract.
type ModelMCPExposure struct {
	ModelID    ir.ModelID
	Operations []ir.Operation
	Span       ir.SourceSpan
}

func normalizeMCPModelExposure(compilation ir.CompilationIR, declarations []methods.ModelMCPExposure, publicGraphQL bool) ([]ModelMCPExposure, []ir.Diagnostic) {
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	contracts := make(map[ir.ModelID]ir.ModelContractIR, len(compilation.Contract.Models))
	for _, contract := range compilation.Contract.Models {
		contracts[contract.ModelID] = contract
	}

	var diagnostics []ir.Diagnostic
	result := make([]ModelMCPExposure, 0, len(declarations))
	for _, declaration := range declarations {
		model, contract := models[declaration.ModelID], contracts[declaration.ModelID]
		if !declaration.Explicit && (!publicGraphQL || !contract.Exposed) {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_INHERITANCE", "MCP requires public GraphQL operations to inherit or an explicit MCPOperations list", declaration.Span))
			continue
		}
		unavailable := graphqlschema.UnavailableModelOperations(compilation, model, contract, declaration.Operations, declaration.Explicit)
		operations := make([]ir.Operation, 0, len(declaration.Operations))
		for _, operation := range declaration.Operations {
			reason := unavailable[operation]
			if reason == "" {
				operations = append(operations, operation)
			} else if declaration.Explicit {
				diagnostics = append(diagnostics, ir.NewError("P14_MCP_OPERATION_UNAVAILABLE", fmt.Sprintf("model %s operation %s %s", model.Go.Name, operation, reason), declaration.Span))
			}
		}
		if !declaration.Explicit && len(operations) == 0 {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_INHERITANCE", "MCP has no available public GraphQL operations to inherit", declaration.Span))
			continue
		}
		result = append(result, ModelMCPExposure{ModelID: declaration.ModelID, Operations: operations, Span: declaration.Span})
	}
	return result, diagnostics
}

func hasPublicGraphQL(contract ir.ContractIR) bool {
	if len(contract.CustomOperations) != 0 {
		return true
	}
	for _, model := range contract.Models {
		if model.Exposed {
			return true
		}
	}
	return false
}
