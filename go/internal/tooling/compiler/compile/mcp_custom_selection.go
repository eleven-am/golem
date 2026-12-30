package compile

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	"github.com/vektah/gqlparser/v2/ast"
)

// MCPCustomProjection is the verified selection tree for a custom result.
type MCPCustomProjection struct {
	Name   string
	Type   ir.GraphQLTypeIR
	Fields []MCPCustomProjection
	Model  ast.SelectionSet
}

func validateMCPCustomSelections(compilation ir.CompilationIR, declarations []methods.MCPCustomOperation, privateTypes []ir.GraphQLTypeDefinitionIR) []ir.Diagnostic {
	var diagnostics []ir.Diagnostic
	for _, declaration := range declarations {
		_, findings := ResolveMCPCustomProjection(compilation, declaration, privateTypes)
		diagnostics = append(diagnostics, findings...)
	}
	return diagnostics
}

// ResolveMCPCustomProjection resolves Go field witnesses against the registered
// output types. The generator and compiler share this walk so diagnostics describe
// the same projection that the fixed MCP document publishes.
func ResolveMCPCustomProjection(compilation ir.CompilationIR, declaration methods.MCPCustomOperation, privateTypes []ir.GraphQLTypeDefinitionIR) (MCPCustomProjection, []ir.Diagnostic) {
	resolver := customProjectionResolver{
		compilation: compilation, definitions: make(map[string]ir.GraphQLTypeDefinitionIR),
		models:   make(map[ir.ModelID]string, len(compilation.Contract.Models)),
		fallback: make(map[string]*methods.MCPCustomSelection, len(declaration.Selections)),
		compiled: make(map[*methods.MCPCustomSelection]ast.SelectionSet),
		missing:  make(map[string]bool), active: make(map[string]bool),
	}
	for _, set := range [][]ir.GraphQLTypeDefinitionIR{compilation.Contract.GraphQLTypes, privateTypes} {
		for _, definition := range set {
			resolver.definitions[definition.Name] = definition
		}
	}
	for _, model := range compilation.Contract.Models {
		resolver.models[model.ModelID] = model.GraphQLName
	}
	for i := range declaration.Selections {
		selection := &declaration.Selections[i]
		resolver.fallback[resolver.models[selection.Model]] = selection
	}
	result := resolver.resolve(declaration.Operation.Result, declaration.ResultFields, nil, declaration.Span)
	for i := range declaration.Selections {
		selection := &declaration.Selections[i]
		if _, found := resolver.compiled[selection]; !found {
			resolver.error(fmt.Sprintf("MCPSelect model %s does not occur in the result", resolver.models[selection.Model]), selection.Span)
		}
	}
	names := make([]string, 0, len(resolver.missing))
	for name := range resolver.missing {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		resolver.diagnostics = append(resolver.diagnostics, ir.NewError("P14_CUSTOM_MCP_SELECT_REQUIRED", fmt.Sprintf("MCP result requires an explicit selection for model %s", name), declaration.Span))
	}
	return result, resolver.diagnostics
}

type customProjectionResolver struct {
	compilation ir.CompilationIR
	definitions map[string]ir.GraphQLTypeDefinitionIR
	models      map[ir.ModelID]string
	fallback    map[string]*methods.MCPCustomSelection
	compiled    map[*methods.MCPCustomSelection]ast.SelectionSet
	missing     map[string]bool
	active      map[string]bool
	diagnostics []ir.Diagnostic
}

func (resolver *customProjectionResolver) error(message string, span ir.SourceSpan) {
	resolver.diagnostics = append(resolver.diagnostics, ir.NewError("P14_CUSTOM_MCP_SELECT", message, span))
}

func (resolver *customProjectionResolver) resolve(value ir.GraphQLTypeIR, fields []methods.MCPCustomResultField, model *methods.MCPCustomSelection, span ir.SourceSpan) MCPCustomProjection {
	node := MCPCustomProjection{Type: value}
	for value.Kind == ir.GraphQLTypeList && value.Element != nil {
		value = *value.Element
	}
	if len(fields) != 0 && value.Kind != ir.GraphQLTypeObject {
		resolver.error("MCPResultField requires a registered output object at this result path", fields[0].Span)
	}
	if model != nil && value.Kind != ir.GraphQLTypeModel {
		resolver.error("nested MCPSelect requires a model row at this result path", model.Span)
	}
	switch value.Kind {
	case ir.GraphQLTypeModel:
		node.Model = resolver.selectModel(value.Name, model)
	case ir.GraphQLTypeObject:
		node.Fields = resolver.selectObject(value.Name, fields, span)
	}
	return node
}

func (resolver *customProjectionResolver) selectModel(name string, selection *methods.MCPCustomSelection) ast.SelectionSet {
	if selection == nil {
		selection = resolver.fallback[name]
		if selection == nil {
			resolver.missing[name] = true
			return nil
		}
	} else if resolver.models[selection.Model] != name {
		resolver.error(fmt.Sprintf("MCPSelect model %s does not match model %s at this result path", resolver.models[selection.Model], name), selection.Span)
		return nil
	}
	if fields, found := resolver.compiled[selection]; found {
		return fields
	}
	fields, err := projection.CompileModelProjection(resolver.compilation, selection.Model, selection.Fields, nil)
	if err != nil {
		resolver.diagnostics = append(resolver.diagnostics, ir.NewError("P14_MCP_SELECT", err.Error(), selection.Span))
	}
	resolver.compiled[selection] = fields
	return fields
}

func (resolver *customProjectionResolver) selectObject(name string, fields []methods.MCPCustomResultField, span ir.SourceSpan) []MCPCustomProjection {
	definition := resolver.definitions[name]
	if len(definition.Fields) == 0 || resolver.active[name] {
		resolver.error(fmt.Sprintf("MCP result has a missing or recursive output shape %s", name), span)
		return nil
	}
	resolver.active[name] = true
	defer delete(resolver.active, name)
	selected := make(map[string]methods.MCPCustomResultField, len(fields))
	for _, field := range fields {
		switch {
		case field.Owner != definition.Go:
			resolver.error(fmt.Sprintf("MCPResultField accessor must use output type %s", definition.Go.Name), field.Span)
		case !slices.ContainsFunc(definition.Fields, func(member ir.GraphQLObjectFieldIR) bool { return member.GoName == field.GoName }):
			resolver.error(fmt.Sprintf("MCPResultField %s is not published by output type %s", field.GoName, name), field.Span)
		default:
			if _, duplicate := selected[field.GoName]; duplicate {
				resolver.error(fmt.Sprintf("MCPResultField %s is selected more than once at this result path", field.GoName), field.Span)
				continue
			}
			selected[field.GoName] = field
		}
	}
	nodes := make([]MCPCustomProjection, 0, len(definition.Fields))
	for _, member := range definition.Fields {
		field, explicit := selected[member.GoName]
		if len(fields) != 0 && !explicit {
			continue
		}
		fieldSpan := span
		if explicit {
			fieldSpan = field.Span
		}
		child := resolver.resolve(member.Type, field.Fields, field.Model, fieldSpan)
		child.Name = member.Name
		nodes = append(nodes, child)
	}
	return nodes
}
