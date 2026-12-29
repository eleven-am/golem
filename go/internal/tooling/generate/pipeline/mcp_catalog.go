package pipeline

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/graphql/operation"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

const mcpCatalogFilename = "zz_golem_mcp.catalog.json"

// MCPCatalog returns the current catalog for inspection, including an empty
// tool list for applications that do not expose tools.
func (analysis *Analysis) MCPCatalog() ([]byte, error) {
	built, err := analysis.compileToolCatalog()
	return built.Published, err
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
			registrations = append(registrations, catalog.DocumentRegistration{Path: document.Path, OperationName: document.OperationName})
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
		for _, document := range documents {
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

func (analysis *Analysis) mcpCatalogArtifact() (*manifest.Artifact, error) {
	built, err := analysis.compileToolCatalog()
	if err != nil || len(built.Executables) == 0 {
		return nil, err
	}
	path, err := moduleRelative(analysis.compiled.ModuleDir, filepath.Join(analysis.request.AppPackage.Directory, mcpCatalogFilename))
	if err != nil {
		return nil, err
	}
	contents := append([]byte(metadataHeader+"\n"), built.Published[2:]...)
	return &manifest.Artifact{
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
