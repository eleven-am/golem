package compile

import "github.com/eleven-am/golem/go/internal/compiler/ir"

// MCPDescriptions returns the declarations reachable from registered custom
// tool inputs and outputs. Selection-driven model fields are supplied by the
// catalog once it has resolved the tool's projection.
func MCPDescriptions(result Result, compilation ir.CompilationIR) []ir.Description {
	if len(result.MCPCustom) == 0 {
		return nil
	}
	types := make(map[string]ir.GraphQLTypeDefinitionIR)
	for _, definitions := range [][]ir.GraphQLTypeDefinitionIR{compilation.Contract.GraphQLTypes, result.MCPTypes} {
		for _, definition := range definitions {
			types[definition.Name] = definition
		}
	}
	reachable := make(map[string]bool)
	var visit func(ir.GraphQLTypeIR)
	visit = func(value ir.GraphQLTypeIR) {
		if value.Kind == ir.GraphQLTypeList && value.Element != nil {
			visit(*value.Element)
			return
		}
		if reachable[value.Name] {
			return
		}
		switch value.Kind {
		case ir.GraphQLTypeEnum:
			reachable[value.Name] = true
		case ir.GraphQLTypeInputObject, ir.GraphQLTypeObject:
			reachable[value.Name] = true
			for _, field := range types[value.Name].Fields {
				visit(field.Type)
			}
		}
	}

	var descriptions []ir.Description
	for _, tool := range result.MCPCustom {
		name := tool.NameOverride
		if name == "" {
			name = tool.Operation.Name
		}
		for _, doc := range tool.Descriptions {
			doc.Type = "MCP"
			doc.Field = name
			if doc.Argument == "" {
				doc.Text = tool.Description
			}
			descriptions = append(descriptions, doc)
		}
		for _, argument := range tool.Operation.Arguments {
			visit(argument.Type)
		}
		visit(tool.Operation.Result)
	}
	for _, source := range [][]ir.Description{result.MCPTypeDescriptions, result.Descriptions, graphQLEnumDescriptions(result, compilation)} {
		for _, doc := range source {
			if reachable[doc.Type] {
				descriptions = append(descriptions, doc)
			}
		}
	}
	return descriptions
}
