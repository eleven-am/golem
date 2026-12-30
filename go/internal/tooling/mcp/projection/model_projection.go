package projection

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

const maxModelProjectionDepth = 64
const maxModelProjectionFields = 4096

// ModelSelection records a statically resolved scalar handle, relation
// selection, or All group. Field and Except use the stable identities carried
// by generated handles. Take is an optional fixed bound on a to-many relation.
type ModelSelection struct {
	Computed *ComputedSelection
	Field    ir.FieldID
	Children []ModelSelection
	All      bool
	Except   []ir.FieldID
	Take     *uint32
}

// CompileModelProjection builds an ordered, fixed GraphQL selection. An
// operation-specific selection replaces the defaults, while preserving their
// exclusions at matching relation paths. When neither selection is declared,
// it expands eligible scalars and enums at the root. The returned selection
// can be used with an internal execution schema when the model is private to MCP.
func CompileModelProjection(compilation ir.CompilationIR, model ir.ModelID, defaults, operation []ModelSelection) (ast.SelectionSet, error) {
	compiler := modelProjectionCompiler{
		models:    make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models)),
		contracts: make(map[ir.ModelID]ir.ModelContractIR, len(compilation.Contract.Models)),
		relations: make(map[ir.RelationID]ir.RelationIR, len(compilation.Model.Relations)),
		objects:   make(map[string]ir.GraphQLTypeDefinitionIR),
		active:    make(map[ir.RelationID]bool),
	}
	for _, model := range compilation.Model.Models {
		compiler.models[model.ID] = model
	}
	for _, contract := range compilation.Contract.Models {
		compiler.contracts[contract.ModelID] = contract
	}
	for _, relation := range compilation.Model.Relations {
		compiler.relations[relation.ID] = relation
	}
	for _, definition := range compilation.Contract.GraphQLTypes {
		compiler.objects[definition.Name] = definition
	}
	path := compiler.contracts[model].GraphQLName
	if path == "" {
		path = string(model)
	}
	if defaults == nil && operation == nil {
		defaults = []ModelSelection{{All: true}}
	}
	var ceiling *projectionExclusions
	if defaults != nil {
		selection, exclusions, err := compiler.object(model, path, defaults, nil, 1)
		if err != nil || operation == nil {
			return selection, err
		}
		ceiling = exclusions
		compiler.fields = 0
	}
	selection, _, err := compiler.object(model, path, operation, ceiling, 1)
	return selection, err
}

type projectionExclusions struct {
	fields   map[ir.FieldID]bool
	children map[ir.FieldID]*projectionExclusions
}

type modelProjectionCompiler struct {
	objects   map[string]ir.GraphQLTypeDefinitionIR
	models    map[ir.ModelID]ir.ModelDeclIR
	contracts map[ir.ModelID]ir.ModelContractIR
	relations map[ir.RelationID]ir.RelationIR
	active    map[ir.RelationID]bool
	fields    int
}

func (compiler *modelProjectionCompiler) object(modelID ir.ModelID, path string, selections []ModelSelection, ceiling *projectionExclusions, depth int) (ast.SelectionSet, *projectionExclusions, error) {
	if depth > maxModelProjectionDepth {
		return nil, nil, fmt.Errorf("MCP selection %s exceeds depth %d", path, maxModelProjectionDepth)
	}
	model, modelOK := compiler.models[modelID]
	contract, contractOK := compiler.contracts[modelID]
	if !modelOK || !contractOK {
		return nil, nil, fmt.Errorf("MCP selection %s targets an unknown model", path)
	}
	logical := make(map[ir.FieldID]ir.FieldIR, len(model.Fields))
	for _, field := range model.Fields {
		logical[field.ID] = field
	}
	fields := make(map[ir.FieldID]ir.FieldContractIR, len(contract.Fields))
	for _, field := range contract.Fields {
		fields[field.FieldID] = field
	}

	exclusions := &projectionExclusions{fields: make(map[ir.FieldID]bool), children: make(map[ir.FieldID]*projectionExclusions)}
	if ceiling != nil {
		for id := range ceiling.fields {
			exclusions.fields[id] = true
		}
	}
	allDeclared := false
	for _, selection := range selections {
		if !selection.All {
			continue
		}
		if allDeclared || selection.Computed != nil || selection.Field != "" || selection.Children != nil || selection.Take != nil {
			return nil, nil, fmt.Errorf("MCP selection %s has an invalid or repeated All group", path)
		}
		allDeclared = true
		seen := make(map[ir.FieldID]bool, len(selection.Except))
		for _, id := range selection.Except {
			if !eligibleAllField(logical[id], fields[id]) {
				return nil, nil, fmt.Errorf("MCP selection %s cannot exclude field %q because it is not eligible for All", path, id)
			}
			if seen[id] {
				return nil, nil, fmt.Errorf("MCP selection %s excludes field %q more than once", path, id)
			}
			seen[id] = true
			exclusions.fields[id] = true
		}
	}

	var result ast.SelectionSet
	selectedID := make(map[ir.FieldID]bool)
	for _, selection := range selections {
		var expanded []ModelSelection
		if selection.All {
			for _, field := range orderedProjectionFields(model.Fields) {
				if eligibleAllField(field, fields[field.ID]) && !exclusions.fields[field.ID] {
					expanded = append(expanded, ModelSelection{Field: field.ID})
				}
			}
		} else {
			expanded = []ModelSelection{selection}
		}
		for _, item := range expanded {
			if item.Computed != nil {
				computedPath := path + "." + item.Computed.Name
				id := ir.FieldID("computed:" + item.Computed.Name)
				compiler.fields++
				if selectedID[id] || compiler.fields > maxModelProjectionFields {
					return nil, nil, fmt.Errorf("MCP selection %s is repeated or exceeds %d fields", computedPath, maxModelProjectionFields)
				}
				selectedID[id] = true
				var childCeiling *projectionExclusions
				if ceiling != nil {
					childCeiling = ceiling.children[id]
				}
				output, nested, err := compiler.computed(modelID, computedPath, item.Computed, childCeiling, depth)
				if err != nil {
					return nil, nil, err
				}
				exclusions.children[id] = nested
				result = append(result, output)
				continue
			}
			field, ok := logical[item.Field]
			if !ok {
				return nil, nil, fmt.Errorf("MCP selection %s uses field %q from another or unknown model", path, item.Field)
			}
			fieldContract := fields[field.ID]
			if !eligibleModelField(fieldContract) {
				return nil, nil, fmt.Errorf("MCP selection %s uses field %s, which is not readable", path, field.GoName)
			}
			fieldPath := path + "." + fieldContract.GraphQLName
			if selectedID[field.ID] {
				return nil, nil, fmt.Errorf("MCP selection %s is selected more than once", fieldPath)
			}
			if exclusions.fields[field.ID] {
				return nil, nil, fmt.Errorf("MCP selection %s is excluded by an All group", fieldPath)
			}
			if len(item.Except) != 0 {
				return nil, nil, fmt.Errorf("MCP selection %s uses Except outside an All group", fieldPath)
			}
			selectedID[field.ID] = true
			compiler.fields++
			if compiler.fields > maxModelProjectionFields {
				return nil, nil, fmt.Errorf("MCP selection %s exceeds %d fields", fieldPath, maxModelProjectionFields)
			}
			var childCeiling *projectionExclusions
			if ceiling != nil {
				childCeiling = ceiling.children[field.ID]
			}
			output, nestedExclusions, err := compiler.field(modelID, field, fieldContract.GraphQLName, fieldPath, item, childCeiling, depth)
			if err != nil {
				return nil, nil, err
			}
			if nestedExclusions != nil {
				exclusions.children[field.ID] = nestedExclusions
			}
			result = append(result, output)
		}
	}
	if len(result) == 0 {
		return nil, nil, fmt.Errorf("MCP selection %s must include at least one readable field", path)
	}
	return result, exclusions, nil
}

func (compiler *modelProjectionCompiler) field(owner ir.ModelID, field ir.FieldIR, name, path string, item ModelSelection, ceiling *projectionExclusions, depth int) (*ast.Field, *projectionExclusions, error) {
	output := &ast.Field{Name: name, Alias: name}
	switch field.Kind {
	case ir.FieldScalar, ir.FieldEnum:
		if field.Scalar == nil || item.Children != nil || item.Take != nil {
			return nil, nil, fmt.Errorf("MCP selection %s must be a scalar field without children or a list bound", path)
		}
		return output, nil, nil
	case ir.FieldScalarList:
		return nil, nil, fmt.Errorf("MCP selection %s is a scalar list without a declared output bound", path)
	case ir.FieldRelation:
		if field.Relation == nil {
			return nil, nil, fmt.Errorf("MCP selection %s has no linked relation", path)
		}
	default:
		return nil, nil, fmt.Errorf("MCP selection %s has an unsupported field kind", path)
	}

	endpoint := field.Relation
	edge, ok := compiler.relations[endpoint.RelationID]
	target := projectionRelationTarget(owner, field.ID, endpoint, edge)
	if !ok || target == "" {
		return nil, nil, fmt.Errorf("MCP selection %s has no matching relation endpoint", path)
	}
	if compiler.active[edge.ID] {
		return nil, nil, fmt.Errorf("MCP selection %s repeats a relation on this path", path)
	}
	if endpoint.Kind == ir.RelationHasMany {
		limit := compiler.contracts[target].Limits
		take := limit.DefaultTake()
		if item.Take != nil {
			take = *item.Take
		}
		if take == 0 || take > math.MaxInt32 || take > limit.PageMaximum() {
			return nil, nil, fmt.Errorf("MCP selection %s requires a positive list bound within the target page limit", path)
		}
		output.Arguments = ast.ArgumentList{&ast.Argument{Name: "take", Value: &ast.Value{Kind: ast.IntValue, Raw: strconv.FormatUint(uint64(take), 10)}}}
	} else if item.Take != nil {
		return nil, nil, fmt.Errorf("MCP selection %s is a to-one relation and cannot have a list bound", path)
	}
	compiler.active[edge.ID] = true
	children, exclusions, err := compiler.object(target, path, item.Children, ceiling, depth+1)
	delete(compiler.active, edge.ID)
	if err != nil {
		return nil, nil, err
	}
	output.SelectionSet = children
	return output, exclusions, nil
}

func projectionRelationTarget(owner ir.ModelID, field ir.FieldID, endpoint *ir.RelationFieldIR, edge ir.RelationIR) ir.ModelID {
	switch endpoint.Role {
	case ir.RelationSource:
		if edge.SourceModel == owner && edge.SourceField == field {
			return edge.TargetModel
		}
	case ir.RelationInverse:
		if edge.TargetModel == owner && edge.InverseField != nil && *edge.InverseField == field {
			return edge.SourceModel
		}
	}
	return ""
}

func eligibleModelField(field ir.FieldContractIR) bool {
	return field.GraphQLName != "" && ir.ModesGraphQLReadable(field.Modes)
}

func eligibleAllField(field ir.FieldIR, contract ir.FieldContractIR) bool {
	return field.Scalar != nil && (field.Kind == ir.FieldScalar || field.Kind == ir.FieldEnum) && eligibleModelField(contract)
}

func orderedProjectionFields(fields []ir.FieldIR) []ir.FieldIR {
	ordered := slices.Clone(fields)
	slices.SortFunc(ordered, func(left, right ir.FieldIR) int {
		if order := cmp.Compare(left.DeclarationOrder, right.DeclarationOrder); order != 0 {
			return order
		}
		return cmp.Compare(left.ID, right.ID)
	})
	return ordered
}
