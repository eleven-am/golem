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

// MCPCustomResultField selects a registered Go output field at its result path.
type MCPCustomResultField struct {
	Owner  ir.GoNamedTypeIR
	GoName string
	Fields []MCPCustomResultField
	Model  *MCPCustomSelection
	Span   ir.SourceSpan
}

func (in *interpreter) evalMCPResultFields(calls []*ast.CallExpr) []MCPCustomResultField {
	var fields []MCPCustomResultField
	for _, call := range calls {
		if len(call.Args) == 0 || call.Ellipsis.IsValid() {
			in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPResultField requires a direct output field accessor", call)
			continue
		}
		owner, fieldName := in.mcpResultAccessor(call.Args[0])
		if fieldName == "" {
			in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPResultField accessor must directly return one field on its output object parameter", call.Args[0])
			continue
		}
		field := MCPCustomResultField{Owner: owner, GoName: fieldName, Span: in.span(call)}
		var nested, models []*ast.CallExpr
		for _, expression := range call.Args[1:] {
			option, ok := unparen(expression).(*ast.CallExpr)
			if ok {
				switch in.callOperation(option) {
				case "MCPResultField":
					nested = append(nested, option)
					continue
				case "MCPSelect":
					models = append(models, option)
					continue
				}
			}
			in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPResultField options must be direct MCPResultField or MCPSelect calls", expression)
		}
		switch {
		case len(models) > 1 || len(models) != 0 && len(nested) != 0:
			in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPResultField accepts a single model selection or nested output fields", call)
		case len(models) == 1:
			if selected := in.evalCustomMCPSelections(models); len(selected) != 0 {
				field.Model = &selected[0]
			}
		default:
			field.Fields = in.evalMCPResultFields(nested)
		}
		fields = append(fields, field)
	}
	return fields
}

func (in *interpreter) mcpResultAccessor(expression ast.Expr) (ir.GoNamedTypeIR, string) {
	literal, ok := unparen(expression).(*ast.FuncLit)
	if !ok || len(literal.Body.List) != 1 || len(literal.Type.Params.List) != 1 || len(literal.Type.Params.List[0].Names) != 1 {
		return ir.GoNamedTypeIR{}, ""
	}
	statement, ok := literal.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(statement.Results) != 1 {
		return ir.GoNamedTypeIR{}, ""
	}
	selector, ok := unparen(statement.Results[0]).(*ast.SelectorExpr)
	if !ok {
		return ir.GoNamedTypeIR{}, ""
	}
	parameter := in.pkg.TypesInfo.Defs[literal.Type.Params.List[0].Names[0]]
	selection := in.pkg.TypesInfo.Selections[selector]
	receiver, ok := unparen(selector.X).(*ast.Ident)
	if !ok || in.pkg.TypesInfo.Uses[receiver] != parameter || selection == nil ||
		selection.Kind() != types.FieldVal || len(selection.Index()) != 1 {
		return ir.GoNamedTypeIR{}, ""
	}
	owner := goNamedType(types.Unalias(parameter.Type()))
	if owner == (ir.GoNamedTypeIR{}) {
		return ir.GoNamedTypeIR{}, ""
	}
	return owner, selection.Obj().Name()
}
