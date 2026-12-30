package methods

import (
	"go/ast"
	"go/types"
	"regexp"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

var mcpDocumentOperationName = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

// MCPDocumentDeclaration records an explicitly reviewed GraphQL operation.
type MCPDocumentDeclaration struct {
	Path          string
	OperationName string
	Span          ir.SourceSpan
	Metadata      *catalog.ToolMetadata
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
	metadata := in.evalMCPMetadata(call.Args[3])
	if metadata == nil {
		return MCPDocumentDeclaration{}, false
	}
	return MCPDocumentDeclaration{Path: path, OperationName: operation, Span: in.span(call), Metadata: metadata}, true
}
