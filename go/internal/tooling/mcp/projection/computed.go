package projection

import (
	"fmt"
	"go/types"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

type CustomSelection struct {
	Model  ir.ModelID
	Fields []ModelSelection
	Span   ir.SourceSpan
}

type ResultField struct {
	Owner  ir.GoNamedTypeIR
	GoName string
	Fields []ResultField
	Model  *CustomSelection
	Span   ir.SourceSpan
}

// ComputedSelection is a source-only selector linked to a computed field by name.
type ComputedSelection struct {
	Owner        ir.ModelID
	Name         string
	Arguments    ast.ArgumentList
	ArgumentType types.Type
	Fields       []ResultField
	Model        *CustomSelection
	Span         ir.SourceSpan
}

func (compiler *modelProjectionCompiler) computed(owner ir.ModelID, path string, item *ComputedSelection, ceiling *projectionExclusions, depth int) (*ast.Field, *projectionExclusions, error) {
	for _, field := range compiler.contracts[owner].Computed {
		if field.Name != item.Name {
			continue
		}
		output := &ast.Field{Name: field.Name, Alias: field.Name, Arguments: item.Arguments}
		children, exclusions, err := compiler.computedResult(field.Result, path, item.Fields, item.Model, ceiling, depth)
		output.SelectionSet = children
		return output, exclusions, err
	}
	return nil, nil, fmt.Errorf("MCP selection %s names an unknown computed field", path)
}

func (compiler *modelProjectionCompiler) computedResult(value ir.GraphQLTypeIR, path string, fields []ResultField, model *CustomSelection, ceiling *projectionExclusions, depth int) (ast.SelectionSet, *projectionExclusions, error) {
	for value.Kind == ir.GraphQLTypeList && value.Element != nil && value.MaxItems != 0 {
		value = *value.Element
	}
	switch value.Kind {
	case ir.GraphQLTypeScalar, ir.GraphQLTypeEnum:
		if len(fields) == 0 && model == nil {
			return nil, nil, nil
		}
	case ir.GraphQLTypeModel:
		if model != nil && len(fields) == 0 && compiler.contracts[model.Model].GraphQLName == value.Name {
			return compiler.object(model.Model, path, model.Fields, ceiling, depth+1)
		}
	case ir.GraphQLTypeObject:
		if model == nil && len(fields) != 0 {
			return compiler.computedObject(value.Name, path, fields, ceiling, depth+1)
		}
	}
	return nil, nil, fmt.Errorf("MCP selection %s requires a bounded result and matching explicit object or model projection", path)
}

func (compiler *modelProjectionCompiler) computedObject(name, path string, fields []ResultField, ceiling *projectionExclusions, depth int) (ast.SelectionSet, *projectionExclusions, error) {
	if depth > maxModelProjectionDepth {
		return nil, nil, fmt.Errorf("MCP selection %s exceeds depth %d", path, maxModelProjectionDepth)
	}
	definition := compiler.objects[name]
	selected := map[string]bool{}
	exclusions := &projectionExclusions{children: map[ir.FieldID]*projectionExclusions{}}
	var result ast.SelectionSet
	for _, item := range fields {
		var member ir.GraphQLObjectFieldIR
		for _, candidate := range definition.Fields {
			if candidate.GoName == item.GoName {
				member = candidate
				break
			}
		}
		if definition.Go != item.Owner || member.Name == "" || selected[member.Name] {
			return nil, nil, fmt.Errorf("MCP selection %s uses an invalid or repeated output field %s", path, item.GoName)
		}
		selected[member.Name] = true
		compiler.fields++
		if compiler.fields > maxModelProjectionFields {
			return nil, nil, fmt.Errorf("MCP selection %s exceeds %d fields", path, maxModelProjectionFields)
		}
		id := ir.FieldID(member.Name)
		var childCeiling *projectionExclusions
		if ceiling != nil {
			childCeiling = ceiling.children[id]
		}
		children, nested, err := compiler.computedResult(member.Type, path+"."+member.Name, item.Fields, item.Model, childCeiling, depth)
		if err != nil {
			return nil, nil, err
		}
		exclusions.children[id] = nested
		result = append(result, &ast.Field{Name: member.Name, SelectionSet: children})
	}
	return result, exclusions, nil
}
