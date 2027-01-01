// Package catalog compiles fixed GraphQL documents into MCP tool shapes.
package catalog

import (
	"fmt"
	"strings"

	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"

	"github.com/eleven-am/golem/go/internal/mcpcontract"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
	"github.com/vektah/gqlparser/v2/validator"
)

const maxDocumentBytes = 1 << 20

// Document is a reviewed GraphQL source file and the named operation to expose.
// The caller owns registration and loading of the checked-in source.
type Document struct {
	Metadata             *ToolMetadata
	SourceName           string
	Source               string
	OperationName        string
	Description          string
	FlatResponse         bool
	ReadComplexity       uint32
	JSONWire             bool
	IntegerRanges        map[string]IntegerRange
	EnumWireValues       map[string][]EnumWireValue
	PublicErrors         map[string]string
	ReceiptLookup        *mcpcontract.ReceiptLookup
	KeepNull             []string
	EmbeddedResourceMIME string
}

// IntegerRange is an inclusive bound on a fixed read Int variable.
type IntegerRange struct {
	Minimum int32
	Maximum int32
}

// DocumentTool describes one fixed operation. OutputSchema describes the
// GraphQL data object on success, or its selected root object for a flat read.
type DocumentTool struct {
	OperationName string
	Operation     ast.Operation
	Description   string
	InputSchema   JSONSchema
	OutputSchema  JSONSchema
	FlatRoot      string
}

// JSONSchema is a tool's JSON Schema object.
type JSONSchema map[string]any

// CompileDocument validates the operation against the supplied effective SDL.
// listBounds uses GraphQL Type.field coordinates and must contain only bounds
// the executor enforces. It is optional for shape-only callers.
func CompileDocument(sdl string, document Document, listBounds map[string]int) (DocumentTool, error) {
	return compileDocument(sdl, document, listBounds, nil, false)
}

func compileCatalogDocument(sdl string, document Document, listBounds map[string]int, listDimensions map[string][]int) (DocumentTool, error) {
	return compileDocument(sdl, document, listBounds, listDimensions, true)
}

func compileDocument(sdl string, document Document, listBounds map[string]int, listDimensions map[string][]int, publish bool) (DocumentTool, error) {
	if strings.TrimSpace(document.OperationName) == "" {
		return DocumentTool{}, fmt.Errorf("MCP document requires a named operation")
	}
	if len(document.Source) == 0 || len(document.Source) > maxDocumentBytes {
		return DocumentTool{}, fmt.Errorf("MCP document %q must be between 1 and %d bytes", document.SourceName, maxDocumentBytes)
	}
	schema, err := validator.LoadSchema(validator.Prelude, &ast.Source{Name: "golem.graphql", Input: sdl})
	if err != nil {
		return DocumentTool{}, fmt.Errorf("load MCP GraphQL schema: %w", err)
	}
	parsed, err := parser.ParseQuery(&ast.Source{Name: document.SourceName, Input: document.Source})
	if err != nil {
		return DocumentTool{}, fmt.Errorf("parse MCP document %q: %w", document.SourceName, err)
	}
	if failures := validator.Validate(schema, parsed); len(failures) != 0 {
		return DocumentTool{}, fmt.Errorf("validate MCP document %q: %w", document.SourceName, failures)
	}
	operation := parsed.Operations.ForName(document.OperationName)
	if operation == nil || operation.Name != document.OperationName {
		return DocumentTool{}, fmt.Errorf("MCP document %q has no operation named %q", document.SourceName, document.OperationName)
	}
	var root *ast.Definition
	switch operation.Operation {
	case ast.Query:
		root = schema.Query
	case ast.Mutation:
		root = schema.Mutation
	default:
		return DocumentTool{}, fmt.Errorf("MCP document %q: operation %s is unsupported", operation.Name, operation.Operation)
	}
	if document.ReadComplexity > graphqlschema.MaxFixedMCPReadComplexity {
		return DocumentTool{}, fmt.Errorf("MCP document %q: fixed read complexity exceeds %d", document.SourceName, graphqlschema.MaxFixedMCPReadComplexity)
	}
	if document.ReadComplexity != 0 && operation.Operation != ast.Query {
		return DocumentTool{}, fmt.Errorf("MCP document %q: a fixed read complexity requires a query", document.SourceName)
	}
	if len(document.PublicErrors) != 0 && operation.Operation != ast.Query {
		return DocumentTool{}, fmt.Errorf("MCP document %q: public application errors require a query", document.SourceName)
	}
	for code, message := range document.PublicErrors {
		if err := mcpcontract.ValidatePublicError(code, message); err != nil {
			return DocumentTool{}, fmt.Errorf("MCP document %q: %w", document.SourceName, err)
		}
	}
	if document.ReceiptLookup != nil && operation.Operation != ast.Mutation {
		return DocumentTool{}, fmt.Errorf("MCP document %q: a receipt lookup requires a mutation", document.SourceName)
	}
	if len(document.KeepNull) != 0 && !document.JSONWire {
		return DocumentTool{}, fmt.Errorf("MCP document %q: preserving null fields requires MCPJSONWire", document.SourceName)
	}
	if len(document.IntegerRanges) != 0 && operation.Operation != ast.Query {
		return DocumentTool{}, fmt.Errorf("MCP document %q: integer ranges require a query", document.SourceName)
	}
	if len(document.IntegerRanges) != 0 && !document.JSONWire {
		return DocumentTool{}, fmt.Errorf("MCP document %q: integer ranges require MCPJSONWire", document.SourceName)
	}
	if root == nil {
		return DocumentTool{}, fmt.Errorf("MCP document %q: GraphQL schema has no %s root", operation.Name, operation.Operation)
	}
	if len(operation.Directives) != 0 {
		return DocumentTool{}, fmt.Errorf("MCP document %q: operation directives are unsupported", operation.Name)
	}
	if containsIntrospection(operation.SelectionSet, make(map[string]bool)) {
		return DocumentTool{}, fmt.Errorf("MCP document %q: introspection is unsupported", operation.Name)
	}
	keepNull := make(map[string]bool, len(document.KeepNull))
	for _, field := range document.KeepNull {
		if field == "" || keepNull["data."+field] {
			return DocumentTool{}, fmt.Errorf("MCP document %q: invalid or repeated nullable output path %q", document.SourceName, field)
		}
		keepNull["data."+field] = true
	}
	encoder := schemaEncoder{
		keepNull: keepNull, usedNullPaths: make(map[string]bool, len(keepNull)),
		schema: schema, jsonWire: document.JSONWire, integerRanges: document.IntegerRanges, enumWireValues: document.EnumWireValues, listBounds: listBounds, listDimensions: listDimensions, requireBounds: publish,
		requireDocumentation:      publish,
		requireSingleMutationRoot: publish && operation.Operation == ast.Mutation,
		definitions:               make(map[string]JSONSchema),
		variableDescriptions:      make(map[string]string),
	}
	output, err := encoder.selection(root.Name, "data", []selectionBranch{{selections: operation.SelectionSet}}, 0)
	if err != nil {
		return DocumentTool{}, fmt.Errorf("MCP operation %q in %q: %w", operation.Name, document.SourceName, err)
	}
	for _, field := range document.KeepNull {
		if !encoder.usedNullPaths["data."+field] {
			return DocumentTool{}, fmt.Errorf("MCP document %q: %q is not a selected nullable output field", document.SourceName, field)
		}
	}
	if document.EmbeddedResourceMIME != "" {
		if operation.Operation != ast.Query || !document.FlatResponse {
			return DocumentTool{}, fmt.Errorf("MCP document %q: an embedded resource requires a flat query", document.SourceName)
		}
		if err := mcpcontract.ValidateResourceMIME(document.EmbeddedResourceMIME); err != nil {
			return DocumentTool{}, fmt.Errorf("MCP document %q: %w", document.SourceName, err)
		}
	}
	var flatRoot string
	if document.FlatResponse {
		properties, _ := output["properties"].(map[string]JSONSchema)
		required, _ := output["required"].([]string)
		if len(properties) != 1 || len(required) != 1 ||
			properties[required[0]]["type"] != "object" {
			return DocumentTool{}, fmt.Errorf("MCP operation %q in %q: a flat response requires one unconditional non-null object root", operation.Name, document.SourceName)
		}
		flatRoot = required[0]
		output = properties[flatRoot]
		if document.EmbeddedResourceMIME != "" {
			if err := removeResourceEnvelope(output); err != nil {
				return DocumentTool{}, fmt.Errorf("MCP document %q: %w", document.SourceName, err)
			}
		}
	}
	input, err := encoder.variables(operation.VariableDefinitions)
	if err != nil {
		return DocumentTool{}, fmt.Errorf("MCP operation %q in %q: %w", operation.Name, document.SourceName, err)
	}
	description := strings.TrimSpace(document.Description)
	if description == "" {
		description = documentDescription(operation.Description, operation.Comment)
	}
	if description == "" {
		description = encoder.singleRootDescription
	}
	if publish && !graphqlschema.MeaningfulDescription(description, operation.Name) {
		return DocumentTool{}, fmt.Errorf("%s:%d: operation %q requires an authored description", document.SourceName, operation.Position.Line, operation.Name)
	}
	return DocumentTool{
		OperationName: operation.Name, Operation: operation.Operation, Description: description,
		InputSchema: input, OutputSchema: output, FlatRoot: flatRoot,
	}, nil
}

func documentDescription(text string, comments *ast.CommentGroup) string {
	text = strings.TrimSpace(text)
	if text != "" || comments == nil {
		return text
	}
	lines := make([]string, len(comments.List))
	for index, comment := range comments.List {
		lines[index] = strings.TrimSpace(comment.Text())
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
