package methods

import (
	"go/ast"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/model"
)

func (in *interpreter) evalMCPInput(call *ast.CallExpr) *MCPInputSelection {
	input := &MCPInputSelection{Span: in.span(call), Fields: make([]ir.FieldID, 0, len(call.Args))}
	if call.Ellipsis.IsValid() {
		in.errorAt("P14_MCP_INPUT", "MCPInput requires direct generated scalar handles", call)
		return input
	}
	seen := map[ir.FieldID]bool{}
	for _, argument := range call.Args {
		handle, ok := in.resolveHandle(argument)
		if !ok || handle.Kind != model.SymbolField {
			in.errorAt("P14_MCP_INPUT_FIELD", "MCPInput requires a direct generated scalar handle of the selected model", argument)
			continue
		}
		if seen[handle.FieldID] {
			in.errorAt("P14_MCP_INPUT_FIELD_DUPLICATE", "MCPInput lists the field more than once", argument)
			continue
		}
		seen[handle.FieldID] = true
		input.Fields = append(input.Fields, handle.FieldID)
	}
	return input
}
