package pipeline

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/graphql/operation"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

const mcpCatalogFilename = catalog.Filename

// MCPCatalog returns the current catalog for inspection, including an empty
// tool list for applications that do not expose tools.
func (analysis *Analysis) MCPCatalog() ([]byte, error) {
	built, err := analysis.compileToolCatalog()
	return built.Published, err
}

// MCPInspection adds model exposure explanations to the published catalog view.
func (analysis *Analysis) MCPInspection() ([]byte, error) {
	published, err := analysis.MCPCatalog()
	if err != nil || len(analysis.compiled.MCPModels) == 0 {
		return published, err
	}
	var report struct {
		FormatVersion   int                                            `json:"formatVersion"`
		Tools           []json.RawMessage                              `json:"tools"`
		ModelOperations map[ir.ModelID][]compile.MCPModelOperationNote `json:"modelOperations"`
	}
	if err := json.Unmarshal(published, &report); err != nil {
		return nil, err
	}
	report.ModelOperations = make(map[ir.ModelID][]compile.MCPModelOperationNote, len(analysis.compiled.MCPModels))
	for _, model := range analysis.compiled.MCPModels {
		report.ModelOperations[model.ModelID] = model.OperationNotes
	}
	return json.MarshalIndent(report, "", "  ")
}

func (analysis *Analysis) compileToolCatalog() (catalog.DocumentCatalogArtifact, error) {
	compiled := analysis.compiled
	sources, err := customToolDocuments(compiled, analysis.mcpExposure)
	if err != nil {
		return catalog.DocumentCatalogArtifact{}, err
	}
	models, err := modelToolDocuments(compiled, analysis.mcpExposure)
	if err != nil {
		return catalog.DocumentCatalogArtifact{}, err
	}
	sources = append(sources, models...)
	if len(compiled.MCPDocuments) != 0 {
		if analysis.graphqlSchema == nil {
			return catalog.DocumentCatalogArtifact{}, fmt.Errorf("MCPDocument requires an executable GraphQL schema")
		}
		registrations := make([]catalog.DocumentRegistration, 0, len(compiled.MCPDocuments))
		for _, document := range compiled.MCPDocuments {
			registrations = append(registrations, catalog.DocumentRegistration{Path: document.Path, OperationName: document.OperationName, Metadata: document.Metadata, FlatResponse: document.FlatResponse, ReadComplexity: document.ReadComplexity, JSONWire: document.JSONWire, IntegerRanges: document.IntegerRanges, PublicErrors: document.PublicErrors, ReceiptLookup: document.ReceiptLookup, KeepNull: document.KeepNull, EmbeddedResourceMIME: document.EmbeddedResourceMIME})
		}
		documents, err := catalog.LoadReviewedDocuments(compiled.ModuleDir, registrations)
		if err != nil {
			return catalog.DocumentCatalogArtifact{}, err
		}
		bounds, err := publicToolListBounds(analysis.compilation)
		if err != nil {
			return catalog.DocumentCatalogArtifact{}, err
		}
		dimensions := publicToolListDimensions(analysis.compilation)
		writeRoots := documentWriteRoots(analysis.compilation)
		enumWireValues := mcpEnumWireValues(analysis.compilation)
		for _, document := range documents {
			if document.JSONWire {
				document.EnumWireValues = enumWireValues
			}
			writable, err := reviewedDocumentWrites(analysis.graphqlSchema.SDL, document, writeRoots)
			if err != nil {
				return catalog.DocumentCatalogArtifact{}, fmt.Errorf("MCP document %s: %w", document.SourceName, err)
			}
			sources = append(sources, catalog.ToolSource{
				Document: document, SDL: analysis.graphqlSchema.SDL,
				ListBounds: bounds, ListDimensions: dimensions, WritableFields: writable,
			})
		}
	}
	return catalog.BuildToolCatalog(sources)
}

func (analysis *Analysis) mcpCatalogArtifact(built catalog.DocumentCatalogArtifact) (manifest.Artifact, error) {
	path, err := moduleRelative(analysis.compiled.ModuleDir, filepath.Join(analysis.request.AppPackage.Directory, mcpCatalogFilename))
	if err != nil {
		return manifest.Artifact{}, err
	}
	contents := append([]byte(metadataHeader+"\n"), built.Published[2:]...)
	return manifest.Artifact{
		Path: path, Kind: manifest.ArtifactMetadata, Content: contents, GeneratedHeader: metadataHeader,
	}, nil
}

func publicToolListBounds(compilation ir.CompilationIR) (map[string]int, error) {
	compiler, err := operation.New(compilation, operation.Limits{})
	if err != nil {
		return nil, err
	}
	declared, err := compiler.ListBounds()
	if err != nil {
		return nil, err
	}
	bounds := make(map[string]int, len(declared))
	for coordinate, bound := range declared {
		bounds[coordinate] = bound.Maximum
	}
	models := make(map[ir.ModelID]ir.ModelContractIR, len(compilation.Contract.Models))
	for _, model := range compilation.Contract.Models {
		models[model.ModelID] = model
		if model.Exposed && slices.Contains(model.Operations, ir.OperationFindMany) {
			bounds["Query."+model.Roots.FindMany] = int(model.Limits.PageMaximum())
		}
	}
	for _, relation := range compilation.Model.Relations {
		if relation.InverseField == nil {
			continue
		}
		owner, target := models[relation.TargetModel], models[relation.SourceModel]
		if !owner.Exposed || !target.Exposed {
			continue
		}
		for _, field := range owner.Fields {
			if field.FieldID == *relation.InverseField && ir.ModesGraphQLReadable(field.Modes) && field.GraphQLName != "" {
				bounds[owner.GraphQLName+"."+field.GraphQLName] = int(target.Limits.PageMaximum())
				break
			}
		}
	}
	return bounds, nil
}

func publicToolListDimensions(compilation ir.CompilationIR) map[string][]int {
	result := make(map[string][]int)
	register := func(coordinate string, value ir.GraphQLTypeIR) {
		if value.ListDepth() < 2 {
			return
		}
		for _, maximum := range value.ListMaxima() {
			result[coordinate] = append(result[coordinate], int(maximum))
		}
	}
	for _, tool := range compilation.Contract.CustomOperations {
		root := "Query"
		if tool.Operation == ir.CustomOperationMutation {
			root = "Mutation"
		}
		register(root+"."+tool.Name, tool.Result)
	}
	for _, model := range compilation.Contract.Models {
		for _, field := range model.Computed {
			register(model.GraphQLName+"."+field.Name, field.Result)
		}
	}
	for _, object := range compilation.Contract.GraphQLTypes {
		if object.Kind == ir.GraphQLTypeObject {
			for _, field := range object.Fields {
				register(object.Name+"."+field.Name, field.Type)
			}
		}
	}
	return result
}

func mcpEnumWireValues(compilation ir.CompilationIR) map[string][]catalog.EnumWireValue {
	contracts := make(map[ir.EnumID]ir.EnumContractIR)
	for _, enum := range compilation.Contract.Enums {
		contracts[enum.EnumID] = enum
	}
	result := make(map[string][]catalog.EnumWireValue)
	for _, enum := range compilation.Model.Enums {
		contract, exists := contracts[enum.ID]
		if !exists {
			continue
		}
		names := make(map[ir.EnumValueID]string)
		for _, value := range contract.Values {
			names[value.ValueID] = value.GraphQLName
		}
		values := make([]catalog.EnumWireValue, 0, len(names))
		for _, value := range enum.Values {
			if name, exists := names[value.ID]; exists {
				values = append(values, catalog.EnumWireValue{Name: name, Value: value.WireValue})
			}
		}
		result[contract.GraphQLName] = values
	}
	return result
}
