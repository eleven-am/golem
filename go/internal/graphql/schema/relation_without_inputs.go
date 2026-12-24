package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func allRelationWithoutInputTypes(views []modelView, models map[ir.ModelID]ir.ModelDeclIR, contracts map[ir.ModelID]ir.ModelContractIR, enums map[ir.EnumID]ir.EnumContractIR) ([]string, error) {
	types := map[string]string{}
	add := func(name, body string) error {
		if existing, exists := types[name]; exists && existing != body {
			return fmt.Errorf("GraphQL nested input type %s has conflicting relation definitions", name)
		}
		types[name] = body
		return nil
	}
	for _, view := range views {
		for _, field := range declarationOrder(view.model.Fields) {
			plan, err := planRelationInput(view, field, models, contracts)
			if err != nil {
				return nil, err
			}
			if !plan.carriesTargetInput() {
				continue
			}
			targetModel := models[plan.target.ModelID]
			createBody, updateBody, hasCreate, hasUpdate, err := renderWithoutInputPair(targetModel, plan.target, plan.names, models, contracts, view.relations, enums)
			if err != nil {
				return nil, err
			}
			if hasCreate {
				if err := add(plan.names.create, createBody); err != nil {
					return nil, err
				}
			}
			if hasUpdate {
				if err := add(plan.names.update, updateBody); err != nil {
					return nil, err
				}
			}
		}
	}
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]string, len(names))
	for index, name := range names {
		result[index] = types[name]
	}
	return result, nil
}

func renderWithoutInputPair(model ir.ModelDeclIR, contract ir.ModelContractIR, names nestedInputNames, models map[ir.ModelID]ir.ModelDeclIR, contracts map[ir.ModelID]ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR, enums map[ir.EnumID]ir.EnumContractIR) (createBody, updateBody string, hasCreate, hasUpdate bool, err error) {
	relationCreateFields, relationUpdateFields, err := relationOwnedMutationFields(model, contract, relations, names.excluded)
	if err != nil {
		return "", "", false, false, err
	}
	view := modelView{model: model, contract: contract, relations: relations}
	var create, update strings.Builder
	fmt.Fprintf(&create, "input %s {\n", names.create)
	fmt.Fprintf(&update, "input %s {\n", names.update)
	for _, field := range declarationOrder(model.Fields) {
		if containsFieldID(names.excluded, field.ID) {
			continue
		}
		if model.OptimisticConcurrency != nil && field.ID == *model.OptimisticConcurrency {
			continue
		}
		fc, ok := fieldContractByID(contract, field.ID)
		if !ok {
			continue
		}
		if field.Relation != nil {
			plan, planErr := planRelationInput(view, field, models, contracts)
			if planErr != nil {
				return "", "", false, false, planErr
			}
			if len(plan.create) != 0 {
				fmt.Fprintf(&create, "  %s: %sCreateRelationInput%s\n", fc.GraphQLName, plan.prefix, bang(plan.requiredInCreate()))
				hasCreate = true
			}
			if len(plan.update) != 0 {
				fmt.Fprintf(&update, "  %s: %sUpdateRelationInput\n", fc.GraphQLName, plan.prefix)
				hasUpdate = true
			}
			continue
		}
		if field.Scalar == nil || hidden(fc.Modes) || notCallerWritable(fc.Modes) || field.Scalar.DatabaseReadOnly || field.Scalar.Generation != nil {
			continue
		}
		base, _, updateType, scalarErr := scalarGraphQL(field.Scalar.Type, enums)
		if scalarErr != nil {
			return "", "", false, false, scalarErr
		}
		if field.Scalar.Nullable {
			updateType = "Nullable" + updateType
		}
		required := !field.Scalar.Nullable && field.Scalar.Default == nil
		if !relationCreateFields[field.ID] && !hookOwnedCreateField(contract, field.ID) {
			fmt.Fprintf(&create, "  %s: %s%s\n", fc.GraphQLName, base, bang(required))
			hasCreate = true
		}
		if !ir.HasMode(fc.Modes, ir.ModeImmutable) && !relationUpdateFields[field.ID] {
			fmt.Fprintf(&update, "  %s: %s\n", fc.GraphQLName, updateType)
			hasUpdate = true
		}
	}
	create.WriteString("}")
	update.WriteString("}")
	if model.OptimisticConcurrency != nil {
		hasUpdate = false
	}
	return create.String(), update.String(), hasCreate, hasUpdate, nil
}
