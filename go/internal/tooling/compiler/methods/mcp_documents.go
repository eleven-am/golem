package methods

import (
	"fmt"
	"go/ast"
	"go/types"
	"regexp"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

var mcpDocumentOperationName = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

// MCPDocumentDeclaration records an explicitly reviewed GraphQL operation.
type MCPDocumentDeclaration struct {
	Path           string
	OperationName  string
	Span           ir.SourceSpan
	Metadata       *catalog.ToolMetadata
	FlatResponse   bool
	ReadComplexity uint32
}

func (in *interpreter) evalMCPDocument(call *ast.CallExpr, parameter *types.Var, seen map[[2]string]bool) (MCPDocumentDeclaration, bool) {
	if len(call.Args) != 4 || !in.isParameter(call.Args[0], parameter) {
		in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument requires the operations destination, file path, operation name and MCPMetadata", call)
		return MCPDocumentDeclaration{}, false
	}
	path, pathConstant := in.constString(call.Args[1])
	operation, operationConstant := in.constString(call.Args[2])
	if !pathConstant || !operationConstant || strings.TrimSpace(path) == "" || strings.TrimSpace(operation) == "" {
		in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument requires a constant nonempty file path, operation name and MCPMetadata", call)
		return MCPDocumentDeclaration{}, false
	}
	if !mcpDocumentOperationName.MatchString(operation) {
		in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument expects a GraphQL operation name after the file path", call.Args[2])
		return MCPDocumentDeclaration{}, false
	}
	key := [2]string{path, operation}
	if seen[key] {
		in.errorAt("P14_MCP_DOCUMENT_DUPLICATE", "MCPDocument registers the same file and operation more than once", call)
		return MCPDocumentDeclaration{}, false
	}
	seen[key] = true
	declaration := MCPDocumentDeclaration{Path: path, OperationName: operation, Span: in.span(call)}
	metadata := call.Args[3]
	if options, ok := unparen(metadata).(*ast.CallExpr); ok && in.callOperation(options) == "MCPDocumentOptions" {
		if options.Ellipsis.IsValid() || len(options.Args) == 0 {
			in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocumentOptions requires MCPMetadata and direct option calls", options)
			return MCPDocumentDeclaration{}, false
		}
		metadata = options.Args[0]
		if !in.mcpDocumentOptions(options.Args[1:], &declaration) {
			return MCPDocumentDeclaration{}, false
		}
	}
	declaration.Metadata = in.evalMCPMetadata(metadata)
	return declaration, declaration.Metadata != nil
}

func (in *interpreter) mcpDocumentOptions(expressions []ast.Expr, declaration *MCPDocumentDeclaration) bool {
	seen := map[string]bool{}
	for _, expression := range expressions {
		option, _ := unparen(expression).(*ast.CallExpr)
		if option == nil {
			in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument options must be direct calls", expression)
			return false
		}
		name := in.callOperation(option)
		if seen[name] {
			in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument repeats "+name, expression)
			return false
		}
		seen[name] = true
		switch name {
		case "MCPFlatResponse":
			if len(option.Args) != 0 {
				in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPFlatResponse takes no arguments", option)
				return false
			}
			declaration.FlatResponse = true
		case "MCPReadComplexity":
			if len(option.Args) != 1 {
				in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPReadComplexity takes one positive integer constant", option)
				return false
			}
			budget, valid := in.uint32Constant(option.Args[0])
			if !valid || budget > graphqlschema.MaxFixedMCPReadComplexity {
				in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", fmt.Sprintf("MCPReadComplexity requires an integer constant from 1 to %d", graphqlschema.MaxFixedMCPReadComplexity), option)
				return false
			}
			declaration.ReadComplexity = budget
		default:
			in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument expects MCPFlatResponse or MCPReadComplexity options", expression)
			return false
		}
	}
	return true
}
