package compile

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
)

func validateMCPCustomSelections(compilation ir.CompilationIR, declarations []methods.MCPCustomOperation, privateTypes []ir.GraphQLTypeDefinitionIR) []ir.Diagnostic {
	if len(declarations) == 0 {
		return nil
	}
	definitions := make(map[string]ir.GraphQLTypeDefinitionIR)
	for _, set := range [][]ir.GraphQLTypeDefinitionIR{compilation.Contract.GraphQLTypes, privateTypes} {
		for _, definition := range set {
			definitions[definition.Name] = definition
		}
	}
	models := make(map[ir.ModelID]string, len(compilation.Contract.Models))
	for _, model := range compilation.Contract.Models {
		models[model.ModelID] = model.GraphQLName
	}

	var diagnostics []ir.Diagnostic
	for _, declaration := range declarations {
		required := customResultModels(declaration.Operation.Result, definitions)
		for _, selection := range declaration.Selections {
			name := models[selection.Model]
			if !required[name] {
				diagnostics = append(diagnostics, ir.NewError("P14_CUSTOM_MCP_SELECT", fmt.Sprintf("MCPSelect model %s does not occur in the result", name), selection.Span))
				continue
			}
			delete(required, name)
			if _, err := projection.CompileModelProjection(compilation, selection.Model, selection.Fields, nil); err != nil {
				diagnostics = append(diagnostics, ir.NewError("P14_MCP_SELECT", err.Error(), selection.Span))
			}
		}
		names := make([]string, 0, len(required))
		for name := range required {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			diagnostics = append(diagnostics, ir.NewError("P14_CUSTOM_MCP_SELECT_REQUIRED", fmt.Sprintf("MCP result requires an explicit selection for model %s", name), declaration.Span))
		}
	}
	return diagnostics
}

func customResultModels(result ir.GraphQLTypeIR, definitions map[string]ir.GraphQLTypeDefinitionIR) map[string]bool {
	models := make(map[string]bool)
	visited := make(map[string]bool)
	var visit func(ir.GraphQLTypeIR)
	visit = func(value ir.GraphQLTypeIR) {
		switch value.Kind {
		case ir.GraphQLTypeModel:
			models[value.Name] = true
		case ir.GraphQLTypeList:
			if value.Element != nil {
				visit(*value.Element)
			}
		case ir.GraphQLTypeObject:
			if visited[value.Name] {
				return
			}
			visited[value.Name] = true
			for _, field := range definitions[value.Name].Fields {
				visit(field.Type)
			}
		}
	}
	visit(result)
	return models
}
