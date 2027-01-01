package catalog

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/mcpcontract"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/formatter"
	"github.com/vektah/gqlparser/v2/parser"
)

// DocumentCatalogFormatVersion is independent of the public GraphQL contract.
const DocumentCatalogFormatVersion = 2

// DocumentCatalog is the publishable catalog view of the registered documents.
type DocumentCatalog struct {
	FormatVersion int                    `json:"formatVersion"`
	Tools         []DocumentCatalogEntry `json:"tools"`
}

type DocumentCatalogEntry struct {
	ToolMetadata
	Name                 string                     `json:"name"`
	Description          string                     `json:"description"`
	Operation            ast.Operation              `json:"operation"`
	OperationDigest      string                     `json:"operationDigest"`
	InputSchema          JSONSchema                 `json:"inputSchema"`
	OutputSchema         JSONSchema                 `json:"outputSchema"`
	WritableFields       []string                   `json:"writableFields"`
	Page                 *Page                      `json:"page,omitempty"`
	FlatRoot             string                     `json:"flatRoot,omitempty"`
	ReadComplexity       uint32                     `json:"readComplexity,omitempty"`
	JSONWire             bool                       `json:"jsonWire,omitempty"`
	PublicErrors         map[string]string          `json:"publicErrors,omitempty"`
	EmbeddedResourceMIME string                     `json:"embeddedResourceMimeType,omitempty"`
	ReceiptLookup        *mcpcontract.ReceiptLookup `json:"receiptLookup,omitempty"`
}

// Page describes how a generated list translates its opaque continuation to
// the underlying GraphQL selector. The limits exclude the lookahead row.
type Page struct {
	Root    string      `json:"root"`
	Key     string      `json:"key,omitempty"`
	Fields  []PageField `json:"fields"`
	Default uint32      `json:"default"`
	Maximum uint32      `json:"maximum"`
}

type PageField struct {
	Output string `json:"output"`
	Input  string `json:"input"`
}

// ExecutableDocument stays in tooling so the published catalog does not carry
// executable GraphQL text or authorize execution.
type ExecutableDocument struct {
	Name          string
	Description   string
	OperationName string
	Operation     ast.Operation
	Source        string
	Private       bool
	MaxItems      uint32
	Page          *Page
}

type DocumentCatalogArtifact struct {
	Published      []byte
	Executables    []ExecutableDocument
	HasReadOptions bool
}

// ToolSource is a reviewed or generated operation and the schema projection
// used to validate its input and result.
type ToolSource struct {
	Document       Document
	NameOverride   string
	Description    string
	SDL            string
	ListBounds     map[string]int
	ListDimensions map[string][]int
	WritableFields []string
	MaxItems       uint32
	Private        bool
	Page           *Page
}

// BuildDocumentCatalog compiles specifically registered documents in resolved
// tool-name order. Reserved candidates also participate in collision checks.
func BuildDocumentCatalog(sdl string, documents []Document, reserved []NameCandidate, listBounds map[string]int) (DocumentCatalogArtifact, error) {
	sources := make([]ToolSource, 0, len(documents))
	for _, document := range documents {
		sources = append(sources, ToolSource{Document: document, SDL: sdl, ListBounds: listBounds})
	}
	return buildToolCatalog(sources, reserved)
}

// BuildToolCatalog names, validates and freezes all tools through the same
// document compiler. Catalog bytes contain metadata, not operation sources.
func BuildToolCatalog(sources []ToolSource) (DocumentCatalogArtifact, error) {
	return buildToolCatalog(sources, nil)
}

func buildToolCatalog(sources []ToolSource, reserved []NameCandidate) (DocumentCatalogArtifact, error) {
	candidates := make([]NameCandidate, 0, len(sources)+len(reserved))
	candidates = append(candidates, reserved...)
	byCandidate := make(map[NameCandidate]ToolSource, len(sources))
	for _, source := range sources {
		candidate := NameCandidate{Operation: source.Document.OperationName, Source: source.Document.SourceName, NameOverride: source.NameOverride}
		candidates = append(candidates, candidate)
		byCandidate[candidate] = source
	}
	registered, err := RegisterToolNames(candidates)
	if err != nil {
		return DocumentCatalogArtifact{}, err
	}
	published := DocumentCatalog{
		FormatVersion: DocumentCatalogFormatVersion,
		Tools:         make([]DocumentCatalogEntry, 0, len(sources)),
	}
	executables := make([]ExecutableDocument, 0, len(sources))
	var hasReadOptions bool
	for _, named := range registered {
		source, exists := byCandidate[named.NameCandidate]
		if !exists {
			continue
		}
		entry, executable, err := compileToolSource(named.Name, source)
		if err != nil {
			return DocumentCatalogArtifact{}, fmt.Errorf("MCP tool %q from %q: %w", named.Name, source.Document.SourceName, err)
		}
		published.Tools = append(published.Tools, entry)
		executables = append(executables, executable)
		hasReadOptions = hasReadOptions || entry.FlatRoot != "" || entry.ReadComplexity != 0
	}
	if err := validateReceiptLookups(published.Tools); err != nil {
		return DocumentCatalogArtifact{}, err
	}
	encoded, err := json.MarshalIndent(published, "", "  ")
	if err != nil {
		return DocumentCatalogArtifact{}, fmt.Errorf("encode MCP tool catalog: %w", err)
	}
	return DocumentCatalogArtifact{Published: append(encoded, '\n'), Executables: executables, HasReadOptions: hasReadOptions}, nil
}

func compileToolSource(name string, source ToolSource) (DocumentCatalogEntry, ExecutableDocument, error) {
	document := source.Document
	if description := strings.TrimSpace(source.Description); description != "" {
		document.Description = description
	}
	tool, err := compileCatalogDocument(source.SDL, document, source.ListBounds, source.ListDimensions)
	if err != nil {
		return DocumentCatalogEntry{}, ExecutableDocument{}, err
	}
	if err := document.Metadata.Validate(tool.Operation == ast.Mutation); err != nil {
		return DocumentCatalogEntry{}, ExecutableDocument{}, err
	}
	description := tool.Description
	frozen, err := executableSource(document)
	if err != nil {
		return DocumentCatalogEntry{}, ExecutableDocument{}, fmt.Errorf("freeze operation: %w", err)
	}
	writable := slices.Compact(slices.Sorted(slices.Values(source.WritableFields)))
	if writable == nil {
		writable = []string{}
	}
	if source.MaxItems != 0 {
		if properties, ok := tool.InputSchema["properties"].(map[string]JSONSchema); ok {
			size := properties["take"]
			if size == nil && source.Document.FlatResponse {
				size = properties["first"]
			}
			if size != nil {
				size["minimum"] = 1
				size["maximum"] = source.MaxItems
			}
		}
	}
	if source.Page != nil {
		if document.ReadComplexity != 0 {
			return DocumentCatalogEntry{}, ExecutableDocument{}, fmt.Errorf("a fixed read complexity cannot use generated pagination")
		}
		if tool.FlatRoot != "" {
			return DocumentCatalogEntry{}, ExecutableDocument{}, fmt.Errorf("a flat response cannot use generated pagination")
		}
		if err := projectPageSchemas(tool, source.Page, source.MaxItems); err != nil {
			return DocumentCatalogEntry{}, ExecutableDocument{}, err
		}
	}
	digest := sha256.Sum256([]byte(frozen))
	entry := DocumentCatalogEntry{
		Name: name, Description: description, Operation: tool.Operation, ToolMetadata: *document.Metadata,
		OperationDigest: "sha256:" + hex.EncodeToString(digest[:]),
		InputSchema:     tool.InputSchema, OutputSchema: tool.OutputSchema, WritableFields: writable, Page: source.Page,
		FlatRoot: tool.FlatRoot, ReadComplexity: document.ReadComplexity, JSONWire: document.JSONWire, PublicErrors: document.PublicErrors, ReceiptLookup: document.ReceiptLookup, EmbeddedResourceMIME: document.EmbeddedResourceMIME,
	}
	executable := ExecutableDocument{
		Name: name, Description: description, OperationName: tool.OperationName,
		Operation: tool.Operation, Source: frozen, Private: source.Private, MaxItems: source.MaxItems, Page: source.Page,
	}
	return entry, executable, nil
}

func projectPageSchemas(tool DocumentTool, page *Page, bound uint32) error {
	if tool.Operation != ast.Query || page.Default == 0 || page.Default > page.Maximum || page.Maximum >= bound || len(page.Fields) == 0 ||
		(page.Key == "") != (len(page.Fields) == 1) {
		return fmt.Errorf("invalid generated pagination metadata")
	}
	input, _ := tool.InputSchema["properties"].(map[string]JSONSchema)
	output, _ := tool.OutputSchema["properties"].(map[string]JSONSchema)
	take, cursor, rows := input["take"], input["cursor"], output[page.Root]
	if take == nil || cursor == nil || input["skip"] == nil || rows["type"] != "array" {
		return fmt.Errorf("generated pagination requires take, cursor, skip and a list result")
	}
	take["maximum"], take["default"] = page.Maximum, page.Default
	required, _ := tool.InputSchema["required"].([]string)
	input["cursor"] = nullable(JSONSchema{"type": "string"}, !slices.Contains(required, "cursor"))
	input["cursor"]["description"] = "Continues from the cursor returned by a previous page."
	delete(input, "skip")
	outputRequired, _ := tool.OutputSchema["required"].([]string)
	if !slices.Contains(outputRequired, page.Root) {
		return fmt.Errorf("generated pagination requires an unconditional list result")
	}
	rows["maxItems"] = page.Maximum
	next := nullable(JSONSchema{"type": "string"}, true)
	describeShape(next, "The cursor for the next page, or null when traversal is complete.")
	output[page.Root] = object(map[string]JSONSchema{"rows": rows, "next": next}, []string{"rows", "next"})
	describeShape(output[page.Root], "A page of matching rows and a cursor for continuing the query.")
	return nil
}

// executableSource is called after CompileDocument validates the declaration.
// Formatting a selected operation avoids tying review to unrelated operations,
// file moves, comments, or whitespace.
func executableSource(document Document) (string, error) {
	parsed, err := parser.ParseQuery(&ast.Source{Name: document.SourceName, Input: document.Source})
	if err != nil {
		return "", err
	}
	operation := parsed.Operations.ForName(document.OperationName)
	if operation == nil {
		return "", fmt.Errorf("missing GraphQL operation %q", document.OperationName)
	}
	reachable := make(map[string]bool)
	markReachableFragments(operation.SelectionSet, parsed.Fragments, reachable)
	fixed := &ast.QueryDocument{Operations: ast.OperationList{operation}}
	for _, fragment := range parsed.Fragments {
		if reachable[fragment.Name] {
			fixed.Fragments = append(fixed.Fragments, fragment)
		}
	}
	slices.SortFunc(fixed.Fragments, func(left, right *ast.FragmentDefinition) int {
		return cmp.Compare(left.Name, right.Name)
	})
	var source strings.Builder
	formatter.NewFormatter(&source, formatter.WithIndent("  "), formatter.WithoutDescription()).FormatQueryDocument(fixed)
	return source.String(), nil
}

func markReachableFragments(selections ast.SelectionSet, fragments ast.FragmentDefinitionList, reachable map[string]bool) {
	for _, selection := range selections {
		switch selected := selection.(type) {
		case *ast.Field:
			markReachableFragments(selected.SelectionSet, fragments, reachable)
		case *ast.InlineFragment:
			markReachableFragments(selected.SelectionSet, fragments, reachable)
		case *ast.FragmentSpread:
			if reachable[selected.Name] {
				continue
			}
			reachable[selected.Name] = true
			if fragment := fragments.ForName(selected.Name); fragment != nil {
				markReachableFragments(fragment.SelectionSet, fragments, reachable)
			}
		}
	}
}
