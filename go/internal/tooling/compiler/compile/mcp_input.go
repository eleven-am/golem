package compile

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
)

// ModelMCPInput is the effective allowlist for a configured write operation.
// The separate phases let upsert expose a create-only field in its create
// input while keeping it out of the update input.
type ModelMCPInput struct {
	Operation    ir.Operation
	CreateFields []ir.FieldID
	UpdateFields []ir.FieldID
}

func normalizeMCPInputs(logical ir.ModelIR, model ir.ModelDeclIR, contract ir.ModelContractIR, declaration methods.ModelMCPExposure, operations []ir.Operation) ([]ModelMCPInput, []ir.Diagnostic) {
	overrides := make(map[ir.Operation]*methods.MCPInputSelection)
	for _, configuration := range declaration.Configurations {
		if configuration.Input != nil && slices.Contains(operations, configuration.Operation) {
			overrides[configuration.Operation] = configuration.Input
		}
	}
	if declaration.Input == nil && len(overrides) == 0 {
		return nil, nil
	}

	fields, err := graphqlschema.CallerScalarInputs(logical, model, contract)
	if err != nil {
		return nil, []ir.Diagnostic{ir.NewError("P14_MCP_INPUT", err.Error(), declaration.Span)}
	}
	byID := make(map[ir.FieldID]graphqlschema.CallerScalarInput, len(fields))
	for _, field := range fields {
		byID[field.Field] = field
	}
	var diagnostics []ir.Diagnostic
	if declaration.Input != nil {
		diagnostics = validateMCPInputCeiling(declaration.Input, operations, byID)
		if len(diagnostics) != 0 {
			return nil, diagnostics
		}
	}
	var result []ModelMCPInput
	for _, operation := range operations {
		input, override := declaration.Input, overrides[operation]
		create, update := mcpInputPhases(operation)
		if override != nil {
			if !create && !update {
				diagnostics = append(diagnostics, ir.NewError("P14_MCP_INPUT_OPERATION", fmt.Sprintf("MCPInput cannot configure %s, which has no scalar write data", operation), override.Span))
				continue
			}
			input = override
		}
		if input == nil || (!create && !update) {
			continue
		}
		effective, operationDiagnostics := mcpInputForOperation(operation, input, declaration.Input, override != nil, fields, byID)
		diagnostics = append(diagnostics, operationDiagnostics...)
		result = append(result, effective)
	}
	return result, diagnostics
}

func validateMCPInputCeiling(input *methods.MCPInputSelection, operations []ir.Operation, fields map[ir.FieldID]graphqlschema.CallerScalarInput) []ir.Diagnostic {
	for _, operation := range operations {
		create, update := mcpInputPhases(operation)
		if create || update {
			var diagnostics []ir.Diagnostic
			for _, id := range input.Fields {
				field := fields[id]
				if !slices.ContainsFunc(operations, func(operation ir.Operation) bool { return mcpFieldWritable(field, operation) }) {
					diagnostics = append(diagnostics, ir.NewError("P14_MCP_INPUT_FIELD", fmt.Sprintf("field %s is not writable by any selected MCP operation", field.Name), input.Span))
				}
			}
			return diagnostics
		}
	}
	return []ir.Diagnostic{ir.NewError("P14_MCP_INPUT_OPERATION", "MCPInput requires a selected operation with scalar write data", input.Span)}
}

func mcpInputForOperation(operation ir.Operation, input, ceiling *methods.MCPInputSelection, overridden bool, fields []graphqlschema.CallerScalarInput, byID map[ir.FieldID]graphqlschema.CallerScalarInput) (ModelMCPInput, []ir.Diagnostic) {
	var diagnostics []ir.Diagnostic
	result := ModelMCPInput{Operation: operation}
	create, update := mcpInputPhases(operation)
	if create {
		result.CreateFields = make([]ir.FieldID, 0, len(input.Fields))
	}
	if update {
		result.UpdateFields = make([]ir.FieldID, 0, len(input.Fields))
	}
	for _, id := range input.Fields {
		field := byID[id]
		if overridden && ceiling != nil && !slices.Contains(ceiling.Fields, id) {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_INPUT_CEILING", fmt.Sprintf("%s input field %s is outside the model MCPInput ceiling", operation, field.Name), input.Span))
			continue
		}
		if overridden && !mcpFieldWritable(field, operation) {
			diagnostics = append(diagnostics, ir.NewError("P14_MCP_INPUT_FIELD", fmt.Sprintf("field %s is not writable by MCP %s", field.Name, operation), input.Span))
			continue
		}
		if create && field.Create {
			result.CreateFields = append(result.CreateFields, id)
		}
		if update && mcpFieldUpdatable(field, operation) {
			result.UpdateFields = append(result.UpdateFields, id)
		}
	}
	if create {
		for _, field := range fields {
			if field.RequiredCreate && !slices.Contains(result.CreateFields, field.Field) {
				diagnostics = append(diagnostics, ir.NewError("P14_MCP_INPUT_REQUIRED", fmt.Sprintf("%s input needs required create field %s; keep it in MCPInput or supply it through a declared server source", operation, field.Name), input.Span))
			}
		}
	}
	if update && len(result.UpdateFields) == 0 && len(diagnostics) == 0 {
		diagnostics = append(diagnostics, ir.NewError("P14_MCP_INPUT_EMPTY_UPDATE", fmt.Sprintf("%s input requires at least one writable update field", operation), input.Span))
	}
	return result, diagnostics
}

func mcpFieldWritable(field graphqlschema.CallerScalarInput, operation ir.Operation) bool {
	create, update := mcpInputPhases(operation)
	return (create && field.Create) || (update && mcpFieldUpdatable(field, operation))
}

func mcpFieldUpdatable(field graphqlschema.CallerScalarInput, operation ir.Operation) bool {
	if operation == ir.OperationUpdateMany {
		return field.UpdateMany
	}
	return field.Update
}

func mcpInputPhases(operation ir.Operation) (create, update bool) {
	switch operation {
	case ir.OperationCreate:
		return true, false
	case ir.OperationUpdate, ir.OperationUpdateMany:
		return false, true
	case ir.OperationUpsert:
		return true, true
	default:
		return false, false
	}
}
