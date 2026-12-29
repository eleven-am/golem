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
	case patch.Operations != nil:
		patch.IndexSearchDisabled = true
	}
	in.graphql = patch
	if mcp == nil {
		return
	}

	operations, explicit := in.evalMCPOperations(mcp)
	if !explicit {
		switch {
		case patch.Operations != nil:
			operations = append(operations, (*patch.Operations)...)
		case graphQLDefaults != nil:
			operations = []ir.Operation{ir.OperationFindOne, ir.OperationFindMany, ir.OperationCreate, ir.OperationUpdate}
		}
		if len(operations) == 0 {
			in.errorAt("P14_MCP_INHERITANCE", "MCP requires MCPOperations or GraphQL operations to inherit", mcp)
			return
		}
	}
	slices.Sort(operations)
	in.mcpExposure = &ModelMCPExposure{ModelID: in.model.ID, Operations: operations, Explicit: explicit, Span: in.span(mcp)}
}

func (in *interpreter) evalMCPOperations(mcp *ast.CallExpr) ([]ir.Operation, bool) {
	var operations []ir.Operation
	explicit := false
	for _, expression := range mcp.Args {
		option, ok := unparen(expression).(*ast.CallExpr)
		if !ok || in.callOperation(option) != "MCPOperations" {
			in.errorAt("P14_MCP_OPTION", "MCP accepts a direct MCPOperations call", expression)
			continue
		}
		if explicit {
			in.errorAt("P14_MCP_OPERATIONS_DUPLICATE", "MCPOperations may be declared only once", option)
			continue
		}
		explicit = true
		operations = make([]ir.Operation, 0, len(option.Args))
		seen := map[ir.Operation]bool{}
		for _, argument := range option.Args {
			mcpName, ok := strings.CutPrefix(in.constantName(argument), "MCP")
			operation, supported := graphqlOperation("GraphQL" + mcpName)
			if !ok || !supported {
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
	}
	return operations, explicit
}
