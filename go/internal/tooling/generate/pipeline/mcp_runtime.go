package pipeline

import (
	"fmt"
	"path/filepath"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
)

func (analysis *Analysis) emitMCPArtifacts() ([]manifest.Artifact, error) {
	built, err := analysis.compileToolCatalog()
	if err != nil || len(built.Executables) == 0 {
		return nil, err
	}
	catalogArtifact, err := analysis.mcpCatalogArtifact(built)
	if err != nil {
		return nil, err
	}
	req := graphqlcodegen.MCPRequest{
		PackageName: analysis.request.AppPackage.PackageName, AppImportPath: analysis.request.AppPackage.ImportPath,
		GolemImportPath: analysis.request.GolemImportPath, Actor: analysis.compilation.Model.Schema.Actor, Catalog: built, PublicGraphQL: analysis.graphqlSchema != nil,
	}
	for _, tool := range built.Executables {
		if tool.Private && req.Private == nil {
			exposure := analysis.mcpExposure
			if exposure == nil {
				return nil, fmt.Errorf("private MCP schema has no executable roots")
			}
			req.Private = &graphqlcodegen.MCPExecutionView{
				SDL: exposure.schema.SDL, Compilation: exposure.compilation,
				MutationModels: graphqlMutationModels(exposure.compilation),
			}
		} else if !tool.Private && req.Public == nil {
			req.Public = &graphqlcodegen.MCPExecutionView{
				SDL: analysis.graphqlSchema.SDL, Compilation: analysis.compilation,
				MutationModels: graphqlMutationModels(analysis.compilation),
			}
		}
	}
	source, err := graphqlcodegen.EmitMCP(req)
	if err != nil {
		return nil, fmt.Errorf("emit MCP application capability: %w", err)
	}
	path := filepath.Join(analysis.request.AppPackage.Directory, graphqlcodegen.MCPFilename)
	bridge, err := goArtifact(analysis.compiled.ModuleDir, path, manifest.ArtifactMCPGo, source)
	if err != nil {
		return nil, err
	}
	return []manifest.Artifact{catalogArtifact, bridge}, nil
}
