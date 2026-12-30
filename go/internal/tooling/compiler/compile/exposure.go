package compile

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
)

// MCPModelOperationNote describes why a model operation is included or omitted.
type MCPModelOperationNote struct {
	Operation ir.Operation `json:"operation"`
	Included  bool         `json:"included"`
	Reason    string       `json:"reason"`
}

// ModelMCPExposure is the normalized operation set for the future MCP catalog.
// It stays outside the persisted model and the public contract.
type ModelMCPExposure struct {
	ModelID          ir.ModelID
	Operations       []ir.Operation
	OperationNotes   []MCPModelOperationNote
	DefaultSelection []projection.ModelSelection
	Configurations   []methods.MCPOperationConfiguration
	Inputs           []ModelMCPInput
	Span             ir.SourceSpan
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
		diagnostics = append(diagnostics, validateMCPModelMetadata(declaration, operations)...)
		diagnostics = append(diagnostics, validateMCPModelSelections(compilation, contract, declaration, operations)...)
		inputs, inputDiagnostics := normalizeMCPInputs(compilation.Model, model, contract, declaration, operations)
		diagnostics = append(diagnostics, inputDiagnostics...)
		result = append(result, ModelMCPExposure{
			ModelID: declaration.ModelID, Operations: operations, DefaultSelection: declaration.DefaultSelection,
			Configurations: declaration.Configurations, Inputs: inputs, Span: declaration.Span,
			OperationNotes: explainMCPModelOperations(declaration, contract, operations, unavailable),
		})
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

func validateMCPModelSelections(compilation ir.CompilationIR, contract ir.ModelContractIR, declaration methods.ModelMCPExposure, operations []ir.Operation) []ir.Diagnostic {
	if declaration.DefaultSelection != nil {
		if _, err := projection.CompileModelProjection(compilation, declaration.ModelID, declaration.DefaultSelection, nil); err != nil {
			return []ir.Diagnostic{ir.NewError("P14_MCP_SELECT", err.Error(), declaration.SelectionSpan)}
		}
	}
	var diagnostics []ir.Diagnostic
	for _, configuration := range declaration.Configurations {
		if !slices.Contains(operations, configuration.Operation) {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_CONFIGURE_UNAVAILABLE", fmt.Sprintf("MCPConfigure requires enabled operation %s", configuration.Operation), configuration.Span))
			continue
		}
		if configuration.Selection != nil {
			switch configuration.Operation {
			case ir.OperationFindOne, ir.OperationFindMany, ir.OperationCreate, ir.OperationUpdate, ir.OperationUpsert, ir.OperationDelete:
				if _, err := projection.CompileModelProjection(compilation, declaration.ModelID, declaration.DefaultSelection, configuration.Selection); err != nil {
					diagnostics = append(diagnostics, ir.NewError("P14_MCP_SELECT", err.Error(), configuration.Span))
				}
			default:
				diagnostics = append(diagnostics, ir.NewError("P14_MCP_SELECT", fmt.Sprintf("MCPSelect requires a model-row result, which %s does not produce", configuration.Operation), configuration.Span))
			}
		}
		if configuration.MaxItems != 0 {
			var limit uint32
			switch configuration.Operation {
			case ir.OperationFindMany:
				limit = contract.Limits.PageMaximum()
			case ir.OperationGroupBy, ir.OperationRelationGroupBy:
				limit = contract.Aggregation.GraphQLMaxGroups
			}
			if limit == 0 || configuration.MaxItems > limit {
				diagnostics = append(diagnostics, ir.NewError("P14_MCP_MAX_ITEMS", fmt.Sprintf("MaxItems(%d) requires a list operation with a limit of at least %d; %s has limit %d", configuration.MaxItems, configuration.MaxItems, configuration.Operation, limit), configuration.Span))
			}
		}
	}
	return diagnostics
}

func explainMCPModelOperations(declaration methods.ModelMCPExposure, contract ir.ModelContractIR, enabled []ir.Operation, unavailable map[ir.Operation]string) []MCPModelOperationNote {
	candidates := slices.Concat(contract.Operations, declaration.Operations)
	slices.Sort(candidates)
	var notes []MCPModelOperationNote
	for _, operation := range slices.Compact(candidates) {
		included := slices.Contains(enabled, operation)
		var reason string
		switch {
		case unavailable[operation] != "":
			reason = unavailable[operation]
		case declaration.Explicit && included:
			reason = "listed in MCPOperations"
		case declaration.Explicit:
			reason = "omitted from MCPOperations"
		case declaration.InheritedDefaults && included:
			reason = "inherited from the default MCP operation set"
		case declaration.InheritedDefaults:
			reason = "requires explicit selection when GraphQL uses defaults"
		case included:
			reason = "inherited from GraphQLOperations"
		default:
			reason = "not in the inherited GraphQL operation set"
		}
		notes = append(notes, MCPModelOperationNote{Operation: operation, Included: included, Reason: reason})
	}
	return notes
}
