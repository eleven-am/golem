package pipeline

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
)

type mcpExposure struct {
	compilation ir.CompilationIR
	schema      graphqlschema.Document
}

func compileMCPExposure(source compile.Result, compilation ir.CompilationIR) (*mcpExposure, []ir.Diagnostic, error) {
	config := graphqlschema.MCPConfig{Types: source.MCPTypes}
	for _, model := range source.MCPModels {
		if len(model.Operations) == 0 {
			continue
		}
		config.Models = append(config.Models, graphqlschema.MCPModelOperations{Model: model.ModelID, Operations: model.Operations})
	}
	for _, custom := range source.MCPCustom {
		config.Custom = append(config.Custom, graphqlextension.CustomOperationDeclaration{Operation: custom.Operation, Span: custom.Span})
	}
	if len(config.Models)+len(config.Custom) == 0 {
		return nil, nil, nil
	}
	private, document, err := graphqlschema.BuildMCP(compilation, config)
	if err != nil {
		return nil, nil, fmt.Errorf("compile private MCP schema: %w", err)
	}
	descriptions := compile.GraphQLDescriptions(source, private)
	descriptions = append(descriptions, source.MCPTypeDescriptions...)
	for _, custom := range source.MCPCustom {
		kind := "Query"
		if custom.Operation.Operation == ir.CustomOperationMutation {
			kind = "Mutation"
		}
		for _, doc := range custom.Descriptions {
			doc.Type = kind
			doc.Field = custom.Operation.Name
			descriptions = append(descriptions, doc)
		}
	}
	described, findings, err := graphqlschema.Describe(document, descriptions)
	if err != nil {
		return nil, nil, fmt.Errorf("render private MCP descriptions: %w", err)
	}
	return &mcpExposure{compilation: private, schema: described}, findings, nil
}

func mergeDocumentationDiagnostics(groups ...[]ir.Diagnostic) []ir.Diagnostic {
	seen := make(map[ir.SourceSpan]bool)
	var merged []ir.Diagnostic
	for _, group := range groups {
		for _, finding := range group {
			if seen[finding.Primary] {
				continue
			}
			seen[finding.Primary] = true
			merged = append(merged, finding)
		}
	}
	ir.SortDiagnostics(merged)
	return merged
}
