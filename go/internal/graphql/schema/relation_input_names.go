package schema

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

type nestedInputNames struct {
	create              string
	update              string
	connectOrCreate     string
	updateWithWhere     string
	updateManyWithWhere string
	upsertWithWhere     string
	upsert              string
	excluded            []ir.FieldID
}

func (names nestedInputNames) all() []string {
	return []string{names.create, names.update, names.connectOrCreate, names.updateWithWhere, names.updateManyWithWhere, names.upsertWithWhere, names.upsert}
}

func relationNestedInputNames(view modelView, field ir.FieldIR, target ir.ModelContractIR) (nestedInputNames, error) {
	relation := relationForField(field, view.relations)
	if relation == nil {
		return nestedInputNames{}, fmt.Errorf("GraphQL relation field %s.%s has no relation", view.contract.GraphQLName, field.ID)
	}
	var backField ir.FieldID
	if field.Relation.Role == ir.RelationSource {
		if relation.InverseField != nil {
			backField = *relation.InverseField
		}
	} else {
		backField = relation.SourceField
	}
	suffix := ""
	if backField != "" {
		back, ok := fieldContractByID(target, backField)
		if !ok || back.GraphQLName == "" {
			return nestedInputNames{}, fmt.Errorf("GraphQL relation %s back field %s has no contract", relation.ID, backField)
		}
		if !ir.HasMode(back.Modes, ir.ModeInternal) {
			suffix = exported(back.GraphQLName)
		}
	}
	if suffix == "" {
		ownerField, _ := fieldContractByID(view.contract, field.ID)
		suffix = exported(view.contract.GraphQLName) + exported(ownerField.GraphQLName)
	}
	prefix := target.GraphQLName
	without := "Without" + suffix + "Input"
	excluded := []ir.FieldID{}
	if backField != "" {
		excluded = append(excluded, backField)
	}
	if field.Relation.Role == ir.RelationInverse {
		excluded = append(excluded, relation.LocalFields...)
	}
	return nestedInputNames{
		create:              prefix + "Create" + without,
		update:              prefix + "Update" + without,
		connectOrCreate:     prefix + "ConnectOrCreate" + without,
		updateWithWhere:     prefix + "UpdateWithWhere" + without,
		updateManyWithWhere: prefix + "UpdateManyWithWhere" + without,
		upsertWithWhere:     prefix + "UpsertWithWhere" + without,
		upsert:              prefix + "Upsert" + without,
		excluded:            excluded,
	}, nil
}
