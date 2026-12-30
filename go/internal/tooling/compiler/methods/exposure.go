package methods

import (
	"go/ast"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func (in *interpreter) evalExpose(call *ast.CallExpr) {
	if in.exposeDeclared {
		in.errorAt("P14_EXPOSE_DUPLICATE", "Expose may be declared only once in GolemModel", call)
		return
	}
	in.exposeDeclared = true
	if in.graphqlDeclared {
		in.errorAt("P14_EXPOSE_GRAPHQL_LEGACY", "GolemModel cannot combine Expose with GraphQL", call)
		return
	}
	var graphQLOptions []ast.Expr
	var graphQLDefaults, mcp *ast.CallExpr
	for _, expression := range call.Args {
		option, ok := unparen(expression).(*ast.CallExpr)
		if !ok {
			in.errorAt("P14_EXPOSE_OPTION", "Expose options must be direct constructor calls", expression)
			continue
		}
		switch in.callOperation(option) {
		case "ExposeGraphQL":
			if graphQLDefaults != nil {
				in.errorAt("P14_EXPOSE_OPTION_DUPLICATE", "ExposeGraphQL may be declared only once", option)
				continue
			}
			graphQLDefaults = option
		case "MCP":
			if mcp != nil {
				in.errorAt("P14_EXPOSE_OPTION_DUPLICATE", "MCP may be declared only once", option)
				continue
			}
			mcp = option
		case "GraphQLHidden":
			in.errorAt("P14_EXPOSE_OPTION", "omit GraphQL exposure to keep the model private", option)
		default:
			graphQLOptions = append(graphQLOptions, expression)
		}
	}

	patch := in.graphqlPatch(call)
	in.evalGraphQLOptions(graphQLOptions, patch)
	switch {
	case graphQLDefaults != nil && patch.Operations != nil:
		in.errorAt("P14_EXPOSE_GRAPHQL_CONFLICT", "ExposeGraphQL and GraphQLOperations select conflicting GraphQL operation sets", graphQLDefaults)
	case graphQLDefaults == nil && patch.Operations == nil:
		patch.Hidden = true
		if mcp == nil {
			in.errorAt("P14_EXPOSE_TRANSPORT_REQUIRED", "Expose requires ExposeGraphQL, GraphQLOperations or MCP", call)
		}
		if len(graphQLOptions) != 0 {
			in.errorAt("P14_EXPOSE_GRAPHQL_REQUIRED", "GraphQL options require ExposeGraphQL or GraphQLOperations inside Expose", graphQLOptions[0])
		}
	case patch.Operations != nil && len(*patch.Operations) == 0:
		// An empty list exposes the model type without generated query roots.
		patch.IndexSearchDisabled = true
	}
	in.graphql = patch
	if mcp == nil {
		return
	}

	exposure := in.evalMCPModelOptions(mcp)
	operations := exposure.Operations
	if !exposure.Explicit {
		switch {
		case patch.Operations != nil:
			operations = append(operations, (*patch.Operations)...)
		case graphQLDefaults != nil:
			exposure.InheritedDefaults = true
			operations = []ir.Operation{ir.OperationFindOne, ir.OperationFindMany, ir.OperationCreate, ir.OperationUpdate}
		}
		if len(operations) == 0 {
			in.errorAt("P14_MCP_INHERITANCE", "MCP requires MCPOperations or GraphQL operations to inherit", mcp)
			return
		}
	}
	slices.Sort(operations)
	exposure.Operations = operations
	in.mcpExposure = &exposure
}

func (in *interpreter) evalMCPModelOptions(mcp *ast.CallExpr) ModelMCPExposure {
	exposure := ModelMCPExposure{ModelID: in.model.ID, Span: in.span(mcp)}
	seenConfigurations := map[ir.Operation]bool{}
	for _, expression := range mcp.Args {
		option, ok := unparen(expression).(*ast.CallExpr)
		if !ok {
			in.errorAt("P14_MCP_OPTION", "MCP options must be direct constructor calls", expression)
			continue
		}
		switch in.callOperation(option) {
		case "MCPOperations":
			if exposure.Explicit {
				in.errorAt("P14_MCP_OPERATIONS_DUPLICATE", "MCPOperations may be declared only once", option)
				continue
			}
			exposure.Explicit = true
			exposure.Operations = in.evalMCPOperationList(option)
		case "MCPSelect":
			if exposure.DefaultSelection != nil {
				in.errorAt("P14_MCP_SELECT_DUPLICATE", "MCPSelect may be declared only once per model or operation", option)
				continue
			}
			exposure.DefaultSelection = in.evalMCPSelection(option)
			exposure.SelectionSpan = in.span(option)
		case "MCPInput":
			if exposure.Input != nil {
				in.errorAt("P14_MCP_INPUT_DUPLICATE", "MCPInput may be declared only once per model or operation", option)
				continue
			}
			exposure.Input = in.evalMCPInput(option)
		case "MCPConfigure":
			configuration, valid := in.evalMCPConfiguration(option)
			if !valid {
				continue
			}
			if seenConfigurations[configuration.Operation] {
				in.errorAt("P14_MCP_CONFIGURE_DUPLICATE", "MCPConfigure repeats an operation", option)
				continue
			}
			seenConfigurations[configuration.Operation] = true
			exposure.Configurations = append(exposure.Configurations, configuration)
		default:
			in.errorAt("P14_MCP_OPTION", "MCP accepts direct MCPOperations, MCPSelect, MCPInput or MCPConfigure calls", expression)
		}
	}
	slices.SortFunc(exposure.Configurations, func(left, right MCPOperationConfiguration) int {
		return strings.Compare(string(left.Operation), string(right.Operation))
	})
	return exposure
}

func (in *interpreter) evalMCPOperationList(option *ast.CallExpr) []ir.Operation {
	operations := make([]ir.Operation, 0, len(option.Args))
	seen := map[ir.Operation]bool{}
	for _, argument := range option.Args {
		operation, valid := in.mcpOperation(argument)
		if !valid {
			in.errorAt("P14_MCP_OPERATION", "MCPOperations accepts only typed golem MCP operation constants", argument)
			continue
		}
		if seen[operation] {
			in.errorAt("P14_MCP_OPERATION_DUPLICATE", "MCPOperations lists the operation more than once", argument)
			continue
		}
		seen[operation] = true
		operations = append(operations, operation)
	}
	return operations
}

func (in *interpreter) mcpOperation(argument ast.Expr) (ir.Operation, bool) {
	name, prefixed := strings.CutPrefix(in.constantName(argument), "MCP")
	operation, known := graphqlOperation("GraphQL" + name)
	return operation, prefixed && known
}
