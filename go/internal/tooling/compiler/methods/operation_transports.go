package methods

import (
	"fmt"
	"go/ast"
	"go/types"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

// MCPCustomOperation is private transport metadata. The public GraphQL
// contract contains Operation only when DefineOperations selects GraphQL too.
type MCPCustomOperation struct {
	Operation            ir.CustomOperationContractIR
	Metadata             *catalog.ToolMetadata
	NameOverride         string
	Description          string
	Descriptions         []ir.Description
	Selections           []MCPCustomSelection
	ResultFields         []MCPCustomResultField
	FlatResponse         bool
	EmbeddedResourceMIME string
	Span                 ir.SourceSpan
}

func (in *interpreter) evalOperationTransports(call *ast.CallExpr, parameter *types.Var, kind ir.CustomOperationKind, definitions []ir.GraphQLTypeDefinitionIR, publicObjects map[string]ir.GraphQLTypeIR, result *operationsResult) {
	if len(call.Args) < 3 || !in.isParameter(call.Args[0], parameter) {
		in.errorAt("P5_CUSTOM_ARITY", "custom operation requires the operations destination, name, and resolver", call)
		return
	}
	options := make([]ast.Expr, 0, len(call.Args)-3)
	var public, mcp, metadataOption *ast.CallExpr
	var selections, resultFields []*ast.CallExpr
	for _, expression := range call.Args[3:] {
		option, ok := unparen(expression).(*ast.CallExpr)
		if !ok {
			options = append(options, expression)
			continue
		}
		switch in.callOperation(option) {
		case "ExposeGraphQL":
			if public != nil {
				in.errorAt("P14_CUSTOM_TRANSPORT_DUPLICATE", "custom operation declares ExposeGraphQL more than once", option)
				return
			}
			public = option
		case "MCPMetadata":
			if metadataOption != nil {
				in.errorAt("P14_MCP_METADATA", "custom operation declares MCPMetadata more than once", option)
				return
			}
			metadataOption = option
		case "MCPSelect":
			selections = append(selections, option)
		case "MCPResultField":
			resultFields = append(resultFields, option)
		case "MCP":
			if mcp != nil {
				in.errorAt("P14_CUSTOM_TRANSPORT_DUPLICATE", "custom operation declares MCP more than once", option)
				return
			}
			mcp = option
		default:
			options = append(options, expression)
		}
	}
	if public == nil && mcp == nil {
		in.errorAt("P14_CUSTOM_TRANSPORT_REQUIRED", "custom operation in DefineOperations requires ExposeGraphQL or MCP", call)
		return
	}
	if mcp == nil && len(selections) != 0 {
		in.errorAt("P14_CUSTOM_MCP_SELECT", "custom MCPSelect requires MCP", selections[0])
		return
	}
	if mcp == nil && len(resultFields) != 0 {
		in.errorAt("P14_CUSTOM_MCP_SELECT", "MCPResultField requires MCP", resultFields[0])
		return
	}
	if mcp == nil && metadataOption != nil {
		in.errorAt("P14_MCP_METADATA", "MCPMetadata requires MCP", metadataOption)
		return
	}
	var metadata *catalog.ToolMetadata
	var name, description string
	var output MCPDocumentDeclaration
	if mcp != nil {
		if metadataOption == nil {
			in.errorAt("P14_MCP_METADATA", "custom MCP operation requires MCPMetadata", mcp)
			return
		}
		metadata = in.evalMCPMetadata(metadataOption)
		if metadata == nil {
			return
		}
		if err := metadata.Validate(kind == ir.CustomOperationMutation); err != nil {
			in.errorAt("P14_MCP_METADATA", err.Error(), metadataOption)
			return
		}
		var valid bool
		name, description, valid = in.evalCustomMCP(mcp, kind, &output)
		if !valid {
			return
		}
	}
	namespace := "graphql-custom"
	if public == nil {
		namespace = "mcp-custom"
		for _, expression := range options {
			option, ok := unparen(expression).(*ast.CallExpr)
			if ok && (in.callOperation(option) == "InvalidateRows" || in.callOperation(option) == "InvalidateFacts") {
				in.errorAt("P14_CUSTOM_GRAPHQL_OPTION", "invalidation options require ExposeGraphQL", expression)
				return
			}
		}
	}
	if public == nil {
		in.privateResultModels = true
		defer func() { in.privateResultModels = false }()
	}
	if public != nil {
		privateObjects := in.objectTypes
		in.objectTypes = publicObjects
		defer func() { in.objectTypes = privateObjects }()
	}
	descriptionStart := len(in.descriptions)
	declaration, valid := in.evalCustomOperation(call, parameter, kind, definitions, options, namespace)
	if !valid {
		return
	}
	if public != nil {
		result.graphql = append(result.graphql, declaration)
	}
	if mcp != nil {
		descriptions := append([]ir.Description(nil), in.descriptions[descriptionStart:]...)
		if public == nil && description != "" {
			for index := range descriptions {
				doc := &descriptions[index]
				if doc.Argument == "" && !graphqlschema.MeaningfulDescription(doc.Text, doc.GoName) {
					doc.Text = description
					doc.GoName = ""
					break
				}
			}
		}
		if description == "" {
			for _, doc := range descriptions {
				if doc.Argument == "" {
					description = doc.Text
					break
				}
			}
		}
		result.mcp = append(result.mcp, MCPCustomOperation{
			Operation: declaration.Operation, Metadata: metadata, NameOverride: name, Description: description,
			Descriptions: descriptions, Selections: in.evalCustomMCPSelections(selections),
			ResultFields: in.evalMCPResultFields(resultFields), Span: declaration.Span,
			FlatResponse: output.FlatResponse, EmbeddedResourceMIME: output.EmbeddedResourceMIME,
		})
	}
	if public == nil {
		in.descriptions = in.descriptions[:descriptionStart]
	}
}

func (in *interpreter) evalCustomMCP(call *ast.CallExpr, kind ir.CustomOperationKind, output *MCPDocumentDeclaration) (name, description string, valid bool) {
	if call.Ellipsis.IsValid() {
		in.errorAt("P14_CUSTOM_MCP_OPTIONS", "custom MCP options must be direct declarations", call)
		return "", "", false
	}
	var text []ast.Expr
	for _, expression := range call.Args {
		option, isCall := unparen(expression).(*ast.CallExpr)
		if isCall {
			switch in.callOperation(option) {
			case "MCPFlatResponse":
				if kind != ir.CustomOperationQuery || output.FlatResponse || len(option.Args) != 0 {
					in.errorAt("P14_CUSTOM_MCP_OPTIONS", "MCPFlatResponse requires a query and may be declared once without arguments", option)
					return "", "", false
				}
				output.FlatResponse = true
				continue
			case "MCPEmbeddedResource":
				if kind != ir.CustomOperationQuery || output.EmbeddedResourceMIME != "" {
					in.errorAt("P14_CUSTOM_MCP_OPTIONS", "MCPEmbeddedResource requires a query and may be declared once", option)
					return "", "", false
				}
				if !in.mcpTransportOption("MCPEmbeddedResource", option, output) {
					return "", "", false
				}
				continue
			}
		}
		text = append(text, expression)
	}
	if len(text) > 2 {
		in.errorAt("P14_CUSTOM_MCP_OPTIONS", "custom MCP accepts at most one constant tool name and description", call)
		return "", "", false
	}
	values := []*string{&name, &description}
	for index, expression := range text {
		value, ok := in.constString(expression)
		if !ok {
			in.errorAt("P14_CUSTOM_MCP_OPTIONS", "custom MCP name and description must be constant strings", expression)
			return "", "", false
		}
		*values[index] = value
	}
	description = strings.TrimSpace(description)
	if description != "" && !graphqlschema.MeaningfulDescription(description, name) {
		in.errorAt("P5_SCHEMA_DESCRIPTION", "custom MCP description must explain what the tool does", text[1])
		return "", "", false
	}
	return name, description, true
}

func (in *interpreter) validateCustomMCPNames(tools []MCPCustomOperation) {
	names := make(map[string]ir.SourceSpan, len(tools))
	for _, tool := range tools {
		name, err := catalog.ResolveToolName(tool.Operation.Name, tool.NameOverride)
		if err != nil {
			in.diagnostics = append(in.diagnostics, ir.NewError("P14_CUSTOM_MCP_NAME", err.Error(), tool.Span))
			continue
		}
		if first, duplicate := names[name]; duplicate {
			diagnostic := ir.NewError("P14_CUSTOM_MCP_NAME_DUPLICATE", fmt.Sprintf("MCP tool name %q is already declared", name), tool.Span)
			diagnostic.Related = []ir.DiagnosticLabel{{Message: "first tool declaration", Span: first}}
			in.diagnostics = append(in.diagnostics, diagnostic)
			continue
		}
		names[name] = tool.Span
	}
}
