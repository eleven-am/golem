package pipeline

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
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
		if tool.Operation != "query" {
			continue
		}
		if tool.Private && req.Private == nil {
			req.Private, err = analysis.privateMCPReads()
			if err != nil {
				return nil, err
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

func (analysis *Analysis) privateMCPReads() (*graphqlcodegen.MCPExecutionView, error) {
	source := analysis.compiled
	source.MCPCustom = slices.DeleteFunc(slices.Clone(source.MCPCustom), func(tool methods.MCPCustomOperation) bool {
		return tool.Operation.Operation != ir.CustomOperationQuery
	})
	source.MCPModels = slices.Clone(source.MCPModels)
	for index := range source.MCPModels {
		source.MCPModels[index].Operations = slices.DeleteFunc(slices.Clone(source.MCPModels[index].Operations), func(operation ir.Operation) bool {
			switch operation {
			case ir.OperationFindOne, ir.OperationFindMany, ir.OperationAggregate, ir.OperationGroupBy, ir.OperationRelationGroupBy:
				return false
			default:
				return true
			}
		})
	}
	exposure, _, err := compileMCPExposure(source, analysis.compilation)
	if err != nil {
		return nil, err
	}
	if exposure == nil {
		return nil, fmt.Errorf("private MCP read schema has no executable roots")
	}
	return &graphqlcodegen.MCPExecutionView{SDL: exposure.schema.SDL, Compilation: exposure.compilation}, nil
}
