package methods

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"math"
	"regexp"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/mcpcontract"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

var mcpDocumentOperationName = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

// MCPDocumentDeclaration records an explicitly reviewed GraphQL operation.
type MCPDocumentDeclaration struct {
	Path                 string
	OperationName        string
	Span                 ir.SourceSpan
	Metadata             *catalog.ToolMetadata
	FlatResponse         bool
	ReadComplexity       uint32
	JSONWire             bool
	IntegerRanges        map[string]catalog.IntegerRange
	PublicErrors         map[string]string
	ReceiptLookup        *mcpcontract.ReceiptLookup
	KeepNull             []string
	EmbeddedResourceMIME string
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
		if seen[name] && name != "MCPIntegerRange" && name != "MCPPublicError" && name != "MCPKeepNull" {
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
		case "MCPJSONWire":
			if len(option.Args) != 0 {
				in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPJSONWire takes no arguments", option)
				return false
			}
			declaration.JSONWire = true
		case "MCPIntegerRange":
			if !in.mcpIntegerRange(option, declaration) {
				return false
			}
		case "MCPPublicError", "MCPReplayReceipt", "MCPKeepNull", "MCPEmbeddedResource":
			if !in.mcpTransportOption(name, option, declaration) {
				return false
			}
		default:
			in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", "MCPDocument expects an MCP document option", expression)
			return false
		}
	}
	return true
}

func (in *interpreter) mcpIntegerRange(option *ast.CallExpr, declaration *MCPDocumentDeclaration) bool {
	const message = "MCPIntegerRange requires a unique variable name and ordered Int constants"
	if len(option.Args) != 3 {
		in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", message, option)
		return false
	}
	name, nameOK := in.constString(option.Args[0])
	minimum, minOK := in.mcpInt32(option.Args[1])
	maximum, maxOK := in.mcpInt32(option.Args[2])
	_, repeated := declaration.IntegerRanges[name]
	if !nameOK || !mcpDocumentOperationName.MatchString(name) || !minOK || !maxOK || minimum > maximum || repeated {
		in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", message, option)
		return false
	}
	if declaration.IntegerRanges == nil {
		declaration.IntegerRanges = make(map[string]catalog.IntegerRange)
	}
	declaration.IntegerRanges[name] = catalog.IntegerRange{Minimum: minimum, Maximum: maximum}
	return true
}

func (in *interpreter) mcpInt32(expression ast.Expr) (int32, bool) {
	value := in.pkg.TypesInfo.Types[expression].Value
	if value == nil || value.Kind() != constant.Int {
		return 0, false
	}
	number, exact := constant.Int64Val(value)
	return int32(number), exact && number >= math.MinInt32 && number <= math.MaxInt32
}

func (in *interpreter) mcpTransportOption(name string, option *ast.CallExpr, declaration *MCPDocumentDeclaration) bool {
	count := 2
	if name == "MCPKeepNull" || name == "MCPEmbeddedResource" {
		count = 1
	}
	values := make([]string, 0, count)
	for _, expression := range option.Args {
		if value, ok := in.constString(expression); ok {
			values = append(values, value)
		}
	}
	var err error
	switch {
	case len(option.Args) != count || len(values) != count:
		err = fmt.Errorf("%s requires %d string constants", name, count)
	case name == "MCPPublicError":
		code, message := values[0], values[1]
		if _, repeated := declaration.PublicErrors[code]; repeated {
			err = fmt.Errorf("MCPPublicError repeats code %q", code)
		} else if err = mcpcontract.ValidatePublicError(code, message); err == nil {
			if declaration.PublicErrors == nil {
				declaration.PublicErrors = make(map[string]string)
			}
			declaration.PublicErrors[code] = message
		}
	case name == "MCPReplayReceipt":
		if values[0] == "" || !mcpDocumentOperationName.MatchString(values[1]) {
			err = fmt.Errorf("MCPReplayReceipt requires a tool and an argument name")
		} else {
			declaration.ReceiptLookup = &mcpcontract.ReceiptLookup{Tool: values[0], Argument: values[1]}
		}
	case name == "MCPEmbeddedResource":
		err = mcpcontract.ValidateResourceMIME(values[0])
		if err == nil {
			declaration.EmbeddedResourceMIME = values[0]
		}
	case name == "MCPKeepNull":
		declaration.KeepNull = append(declaration.KeepNull, values[0])
	}
	if err != nil {
		in.errorAt("P14_MCP_DOCUMENT_REGISTRATION", err.Error(), option)
		return false
	}
	return true
}
