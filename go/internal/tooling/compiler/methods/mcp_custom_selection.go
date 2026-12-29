package methods

import (
	"go/ast"
	"go/types"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
)

// MCPCustomSelection records an explicit selection for a model in a custom
// operation's result. The source span identifies the MCPSelect declaration.
type MCPCustomSelection struct {
	Model  ir.ModelID
	Fields []projection.ModelSelection
	Span   ir.SourceSpan
}

func (in *interpreter) evalCustomMCPSelections(calls []*ast.CallExpr) []MCPCustomSelection {
	var result []MCPCustomSelection
	seen := make(map[ir.ModelID]bool, len(calls))
	for _, call := range calls {
		if len(call.Args) == 0 || call.Ellipsis.IsValid() {
			in.errorAt("P14_MCP_SELECT", "MCPSelect requires one or more direct generated field selections", call)
			continue
		}
		model := in.mcpSelectionModel(call)
		switch {
		case model == "":
			in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPSelect requires a model registered in this schema", call)
		case seen[model]:
			in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPSelect may be declared only once per result model", call)
		default:
			seen[model] = true
			result = append(result, MCPCustomSelection{Model: model, Fields: in.evalMCPSelectionFields(model, call.Args), Span: in.span(call)})
		}
	}
	return result
}

func (in *interpreter) mcpSelectionModel(call *ast.CallExpr) ir.ModelID {
	signature, ok := in.pkg.TypesInfo.TypeOf(call.Fun).(*types.Signature)
	if !ok {
		return ""
	}
	variadic := signature.Params().At(0).Type().(*types.Slice)
	selection := variadic.Elem().(*types.Named)
	named, ok := types.Unalias(selection.TypeArgs().At(0)).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return ""
	}
	for _, model := range in.config.Compilation.Model.Models {
		if model.Go.PackagePath == named.Obj().Pkg().Path() && model.Go.Name == named.Obj().Name() {
			return model.ID
		}
	}
	return ""
}
