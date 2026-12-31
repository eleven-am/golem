package catalog

import (
	"fmt"
	"maps"
	"slices"
	"strings"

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
		omitNull := encoder.jsonWire && first.Name != "__typename" && !first.Definition.Type.NonNull
		if omitNull && encoder.keepNull[fieldPath] {
			encoder.usedNullPaths[fieldPath] = true
			omitNull = false
		}
		if first.Name == "__typename" {
			properties[alias] = JSONSchema{"type": "string", "const": parent, "description": "Identifies the GraphQL type of the selected object."}
		} else {
			children := make([]selectionBranch, 0, len(fields))
			for _, selected := range fields {
				children = append(children, selectionBranch{
					selections:  selected.field.SelectionSet,
					conditional: selected.conditional && len(fields) > 1,
				})
			}
			coordinate := parent + "." + first.Name
			if depth == 0 && len(groups) == 1 {
				encoder.singleRootDescription = strings.TrimSpace(first.Definition.Description)
			}
			bounds, specified := encoder.listDimensions[coordinate]
			if !specified {
				if bound := encoder.listBounds[coordinate]; bound > 0 {
					bounds = []int{bound}
				}
			}
			if err := encoder.checkDescription(first.Definition.Description, first.Name, coordinate, first.Position); err != nil {
				return nil, err
			}
			outputType := *first.Definition.Type
			if omitNull {
				outputType.NonNull = true
			}
			value, err := encoder.output(&outputType, fieldPath, children, depth, bounds)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: %w", first.Position.Src.Name, first.Position.Line, err)
			}
			describeShape(value, first.Definition.Description)
			if omitNull {
				value["x-golem-omit-null"] = true
			}
			properties[alias] = value
		}
		if omitNull {
			continue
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
		if err := encoder.checkDescription(definition.Description, definition.Name, definition.Name, nil); err != nil {
			return nil, err
		}
		shape, err := encoder.selection(definition.Name, path, branches, depth+1)
		if err != nil {
			return nil, err
		}
		describeShape(shape, definition.Description)
		return nullable(shape, !typ.NonNull), nil
	case ast.Scalar, ast.Enum:
		return encoder.outputScalar(definition, path, !typ.NonNull)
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
		encoder.describeDirectiveVariables(directives)
		conditional = conditional || branch.conditional
		if field != nil {
			if err := encoder.describeVariables(field, parent); err != nil {
				return err
			}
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
