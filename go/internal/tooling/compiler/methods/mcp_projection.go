package methods

import (
	"fmt"
	"go/ast"
	"go/types"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
)

func (in *interpreter) evalMCPConfiguration(call *ast.CallExpr) (MCPOperationConfiguration, bool) {
	configuration := MCPOperationConfiguration{Span: in.span(call)}
	if len(call.Args) < 2 || call.Ellipsis.IsValid() {
		in.errorAt("P14_MCP_CONFIGURE", "MCPConfigure requires an operation and at least one direct option", call)
		return configuration, false
	}
	operation, valid := in.mcpOperation(call.Args[0])
	if !valid {
		in.errorAt("P14_MCP_OPERATION", "MCPConfigure requires a typed golem MCP operation constant", call.Args[0])
		return configuration, false
	}
	configuration.Operation = operation
	seen := map[string]bool{}
	for _, expression := range call.Args[1:] {
		option, ok := unparen(expression).(*ast.CallExpr)
		if !ok {
			in.errorAt("P14_MCP_CONFIGURE_OPTION", "MCPConfigure options must be direct constructor calls", expression)
			continue
		}
		name := in.callOperation(option)
		switch name {
		case "MCPSelect", "MCPInput", "MaxItems", "MCPMetadata":
			if seen[name] {
				in.errorAt("P14_MCP_CONFIGURE_DUPLICATE", name+" may be declared only once per operation", option)
				continue
			}
			seen[name] = true
		default:
			in.errorAt("P14_MCP_CONFIGURE_OPTION", "MCPConfigure accepts direct MCPMetadata, MCPSelect, MCPInput or MaxItems calls", expression)
			continue
		}
		switch name {
		case "MCPMetadata":
			configuration.Metadata = in.evalMCPMetadata(option)
			continue
		case "MCPSelect":
			configuration.Selection = in.evalMCPSelection(option)
			continue
		case "MCPInput":
			configuration.Input = in.evalMCPInput(option)
			continue
		}
		if len(option.Args) != 1 || option.Ellipsis.IsValid() {
			in.errorAt("P14_MCP_MAX_ITEMS", "MCPConfigure MaxItems requires one positive constant", option)
			continue
		}
		maximum, valid := in.uint32Constant(option.Args[0])
		if !valid {
			in.errorAt("P14_MCP_MAX_ITEMS", "MCPConfigure MaxItems requires one positive constant", option.Args[0])
			continue
		}
		configuration.MaxItems = maximum
	}
	return configuration, true
}

func (in *interpreter) evalMCPSelection(call *ast.CallExpr) []projection.ModelSelection {
	if in.deferMCPProjection {
		return nil
	}
	if len(call.Args) == 0 || call.Ellipsis.IsValid() {
		in.errorAt("P14_MCP_SELECT", "MCPSelect requires one or more direct generated field selections", call)
		return []projection.ModelSelection{}
	}
	return in.evalMCPSelectionFields(in.model.ID, call.Args)
}

func (in *interpreter) evalMCPSelectionFields(owner ir.ModelID, expressions []ast.Expr) []projection.ModelSelection {
	selections := make([]projection.ModelSelection, 0, len(expressions))
	for _, expression := range expressions {
		if selection, ok := in.evalMCPSelectionField(owner, expression); ok {
			selections = append(selections, selection)
		}
	}
	return selections
}

func (in *interpreter) evalMCPSelectionField(owner ir.ModelID, expression ast.Expr) (projection.ModelSelection, bool) {
	call, isCall := unparen(expression).(*ast.CallExpr)
	if !isCall {
		handle, ok := in.resolveScopeHandle(expression)
		if !ok || handle.ModelID != owner || handle.Kind != model.SymbolField {
			in.errorAt("P14_MCP_SELECT_FIELD", "MCPSelect requires a direct generated scalar handle of the selected model", expression)
			return projection.ModelSelection{}, false
		}
		return projection.ModelSelection{Field: handle.FieldID}, true
	}
	switch in.callOperation(call) {
	case "MCPComputedSelection.Select":
		return in.evalMCPComputed(owner, call)
	case "AllColumns.Except":
		base, ok := unparen(in.receiver(call)).(*ast.CallExpr)
		if !ok || !in.isMCPAll(owner, base) || call.Ellipsis.IsValid() {
			in.errorAt("P14_MCP_SELECT_EXCEPT", "Except must follow the selected model's direct generated All call", call)
			return projection.ModelSelection{}, false
		}
		selection := projection.ModelSelection{All: true}
		for _, argument := range call.Args {
			handle, valid := in.resolveScopeHandle(argument)
			if !valid || handle.ModelID != owner || handle.Kind != model.SymbolField {
				in.errorAt("P14_MCP_SELECT_EXCEPT", "Except requires direct generated scalar handles of the selected model", argument)
				continue
			}
			selection.Except = append(selection.Except, handle.FieldID)
		}
		return selection, true
	case "ToOne.Select", "ToMany.Select":
		handle, ok := in.resolveScopeHandle(in.receiver(call))
		if !ok || handle.ModelID != owner || handle.Kind != model.SymbolRelation || call.Ellipsis.IsValid() || len(call.Args) == 0 {
			in.errorAt("P14_MCP_SELECT_RELATION", "relation Select requires a direct generated relation handle and direct child selections", call)
			return projection.ModelSelection{}, false
		}
		field, found := in.scopeScalar(owner, handle.FieldID)
		relation, linked := in.scopeIndex.relations[handle.RelationID]
		if !found || !linked || field.Relation == nil {
			in.errorAt("P14_MCP_SELECT_RELATION", "relation Select requires a linked relation", call)
			return projection.ModelSelection{}, false
		}
		target := relation.TargetModel
		if field.Relation.Role == ir.RelationInverse {
			target = relation.SourceModel
		}
		return projection.ModelSelection{Field: handle.FieldID, Children: in.evalMCPSelectionFields(target, call.Args)}, true
	default:
		if in.isMCPAll(owner, call) {
			return projection.ModelSelection{All: true}, true
		}
		in.errorAt("P14_MCP_SELECT_FIELD", fmt.Sprintf("MCPSelect cannot use %s; select a generated field, All, a relation Select, or an MCPComputedField Select", types.ExprString(expression)), expression)
		return projection.ModelSelection{}, false
	}
}

func (in *interpreter) isMCPAll(owner ir.ModelID, call *ast.CallExpr) bool {
	function := in.callObject(call)
	if function == nil || function.Name() != "All" || len(call.Args) != 0 || call.Ellipsis.IsValid() {
		return false
	}
	var namespace *types.Var
	switch receiver := unparen(in.receiver(call)).(type) {
	case *ast.Ident:
		namespace, _ = in.pkg.TypesInfo.Uses[receiver].(*types.Var)
	case *ast.SelectorExpr:
		if in.pkg.TypesInfo.Selections[receiver] == nil {
			namespace, _ = in.pkg.TypesInfo.Uses[receiver.Sel].(*types.Var)
		}
	}
	if namespace == nil || namespace.Pkg() == nil || namespace.Pkg().Scope().Lookup(namespace.Name()) != namespace {
		return false
	}
	actual, _, _ := types.LookupFieldOrMethod(namespace.Type(), false, namespace.Pkg(), "All")
	method, _ := actual.(*types.Func)
	if method == nil || method.Origin() != function.Origin() {
		return false
	}
	in.scopeIndex.prepare()
	symbol := in.scopeIndex.symbols[scopeSymbolKey{namespace.Pkg().Path(), "", namespace.Name()}]
	return symbol.Kind == model.SymbolNamespace && symbol.ModelID == owner
}
