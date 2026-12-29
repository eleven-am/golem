package catalog

import (
	"fmt"
	"maps"
	"slices"

	"github.com/vektah/gqlparser/v2/ast"
)

const maxOutputDepth = 64
const maxExpandedSelections = 4096

type selectionBranch struct {
	selections  ast.SelectionSet
	conditional bool
}

type fieldSelection struct {
	field       *ast.Field
	conditional bool
}

func (encoder *schemaEncoder) selection(parent, path string, branches []selectionBranch, depth int) (JSONSchema, error) {
	if depth > maxOutputDepth {
		return nil, fmt.Errorf("MCP output %s: selection exceeds depth %d", path, maxOutputDepth)
	}
	groups := make(map[string][]fieldSelection)
	for _, branch := range branches {
		if err := encoder.collectFields(parent, path, branch, groups); err != nil {
			return nil, err
		}
	}
	if depth == 0 && encoder.requireSingleMutationRoot {
		if len(groups) != 1 {
			return nil, fmt.Errorf("mutation tool requires exactly one possible response root; found %d", len(groups))
		}
		for _, fields := range groups {
			if !slices.ContainsFunc(fields, func(selected fieldSelection) bool {
				return !selected.conditional && selected.field.Name != "__typename"
			}) {
				return nil, fmt.Errorf("mutation tool requires an unconditional executable response root")
			}
		}
	}
	var required []string
	properties := make(map[string]JSONSchema, len(groups))
	for _, alias := range slices.Sorted(maps.Keys(groups)) {
		fields := groups[alias]
		first := fields[0].field
		fieldPath := path + "." + alias
		if first.Name == "__typename" {
			properties[alias] = JSONSchema{"type": "string", "const": parent}
		} else {
			children := make([]selectionBranch, 0, len(fields))
			for _, selected := range fields {
				children = append(children, selectionBranch{
					selections:  selected.field.SelectionSet,
					conditional: selected.conditional && len(fields) > 1,
				})
			}
			coordinate := parent + "." + first.Name
			bounds, specified := encoder.listDimensions[coordinate]
			if !specified {
				if bound := encoder.listBounds[coordinate]; bound > 0 {
					bounds = []int{bound}
				}
			}
			value, err := encoder.output(first.Definition.Type, fieldPath, children, depth, bounds)
			if err != nil {
				return nil, err
			}
			if first.Definition.Description != "" {
				value["description"] = first.Definition.Description
			}
			properties[alias] = value
		}
		for _, selected := range fields {
			if !selected.conditional {
				required = append(required, alias)
				break
			}
		}
	}
	return object(properties, required), nil
}

func (encoder *schemaEncoder) output(typ *ast.Type, path string, branches []selectionBranch, depth int, bounds []int) (JSONSchema, error) {
	if typ.Elem != nil {
		var bound int
		if len(bounds) != 0 {
			bound, bounds = bounds[0], bounds[1:]
		}
		if bound <= 0 && encoder.requireBounds {
			return nil, fmt.Errorf("MCP output %s: list requires an enforced item bound", path)
		}
		items, err := encoder.output(typ.Elem, path+"[]", branches, depth, bounds)
		if err != nil {
			return nil, err
		}
		shape := JSONSchema{"type": "array", "items": items}
		if bound > 0 {
			shape["maxItems"] = bound
		}
		return nullable(shape, !typ.NonNull), nil
	}
	definition := encoder.schema.Types[typ.NamedType]
	switch definition.Kind {
	case ast.Object:
		shape, err := encoder.selection(definition.Name, path, branches, depth+1)
		return nullable(shape, !typ.NonNull), err
	case ast.Scalar, ast.Enum:
		return scalar(definition, path, !typ.NonNull)
	default:
		return nil, fmt.Errorf("MCP output %s: unsupported GraphQL type %s", path, definition.Name)
	}
}

func (encoder *schemaEncoder) collectFields(parent, path string, branch selectionBranch, groups map[string][]fieldSelection) error {
	for _, raw := range branch.selections {
		encoder.selections++
		if encoder.selections > maxExpandedSelections {
			return fmt.Errorf("MCP output %s: selections exceed %d expanded nodes", path, maxExpandedSelections)
		}
		var (
			field      *ast.Field
			directives ast.DirectiveList
			children   ast.SelectionSet
			onType     string
		)
		switch selected := raw.(type) {
		case *ast.Field:
			field, directives = selected, selected.Directives
		case *ast.FragmentSpread:
			directives = selected.Directives
			onType, children = selected.Definition.TypeCondition, selected.Definition.SelectionSet
			if len(selected.Definition.Directives) != 0 {
				return fmt.Errorf("MCP output %s: fragment %s has unsupported definition directives", path, selected.Name)
			}
		case *ast.InlineFragment:
			directives = selected.Directives
			onType, children = selected.TypeCondition, selected.SelectionSet
		}
		included, conditional, err := selectionCondition(directives)
		if err != nil {
			return fmt.Errorf("MCP output %s: %w", path, err)
		}
		if !included {
			continue
		}
		conditional = conditional || branch.conditional
		if field != nil {
			encoder.describeVariables(field)
			alias := field.Alias
			if alias == "" {
				alias = field.Name
			}
			groups[alias] = append(groups[alias], fieldSelection{field: field, conditional: conditional})
			continue
		}
		if onType != "" && onType != parent {
			return fmt.Errorf("MCP output %s: fragment type %s is unsupported on %s", path, onType, parent)
		}
		if err := encoder.collectFields(parent, path, selectionBranch{selections: children, conditional: conditional}, groups); err != nil {
			return err
		}
	}
	return nil
}

func (encoder *schemaEncoder) describeVariables(field *ast.Field) {
	for _, argument := range field.Arguments {
		if argument.Value.Kind != ast.Variable {
			continue
		}
		definition := field.Definition.Arguments.ForName(argument.Name)
		if definition.Description == "" {
			continue
		}
		name := argument.Value.Raw
		if previous, found := encoder.variableDescriptions[name]; !found {
			encoder.variableDescriptions[name] = definition.Description
		} else if previous != definition.Description {
			encoder.variableDescriptions[name] = ""
		}
	}
}

func selectionCondition(directives ast.DirectiveList) (included, conditional bool, err error) {
	for _, directive := range directives {
		if directive.Name != "skip" && directive.Name != "include" {
			return false, false, fmt.Errorf("directive @%s is unsupported", directive.Name)
		}
		condition := directive.Arguments.ForName("if").Value
		if condition.Kind == ast.Variable {
			conditional = true
			continue
		}
		if (condition.Raw == "true") == (directive.Name == "skip") {
			return false, false, nil
		}
	}
	return true, conditional, nil
}

func containsIntrospection(selections ast.SelectionSet, visited map[string]bool) bool {
	for _, raw := range selections {
		switch selected := raw.(type) {
		case *ast.Field:
			if selected.Name == "__type" || selected.Name == "__schema" ||
				containsIntrospection(selected.SelectionSet, visited) {
				return true
			}
		case *ast.InlineFragment:
			if containsIntrospection(selected.SelectionSet, visited) {
				return true
			}
		case *ast.FragmentSpread:
			if !visited[selected.Name] {
				visited[selected.Name] = true
				if containsIntrospection(selected.Definition.SelectionSet, visited) {
					return true
				}
			}
		}
	}
	return false
}
