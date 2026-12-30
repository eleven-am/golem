package compile

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
)

func validateMCPModelMetadata(declaration methods.ModelMCPExposure, operations []ir.Operation) []ir.Diagnostic {
	configurations := make(map[ir.Operation]methods.MCPOperationConfiguration, len(declaration.Configurations))
	for _, configuration := range declaration.Configurations {
		configurations[configuration.Operation] = configuration
	}
	var diagnostics []ir.Diagnostic
	for _, operation := range operations {
		configuration, exists := configurations[operation]
		span := declaration.Span
		if exists {
			span = configuration.Span
		}
		mutation := false
		switch operation {
		case ir.OperationCreate, ir.OperationUpdate, ir.OperationUpsert, ir.OperationDelete, ir.OperationUpdateMany, ir.OperationDeleteMany:
			mutation = true
		}
		if configuration.Metadata == nil {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_METADATA", fmt.Sprintf("MCP operation %s requires MCPMetadata in MCPConfigure", operation), span))
			continue
		}
		if err := configuration.Metadata.Validate(mutation); err != nil {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_METADATA", fmt.Sprintf("MCP operation %s: %v", operation, err), span))
		}
	}
	return diagnostics
}
