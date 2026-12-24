package schema

import (
	"fmt"
	"sort"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// relationOwnedMutationFields identifies scalar correlation fields whose
// values clients author only through a source relation envelope. Emitting
// both forms would make a valid GraphQL input freeze into the P4_NESTED_SHAPE
// overlap that P4 rejects. A relation field that offers clients nothing in a
// parent input does not suppress its scalar correlation fields there.
func relationOwnedMutationFields(model ir.ModelDeclIR, contract ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR, excluded []ir.FieldID) (map[ir.FieldID]bool, map[ir.FieldID]bool, error) {
	createFields := map[ir.FieldID]bool{}
	updateFields := map[ir.FieldID]bool{}
	for _, field := range model.Fields {
		if field.Relation == nil || containsFieldID(excluded, field.ID) {
			continue
		}
		relation, ok := relations[field.Relation.RelationID]
		if !ok {
			return nil, nil, fmt.Errorf("GraphQL relation %s is absent", field.Relation.RelationID)
		}
		if relation.SourceModel != model.ID || relation.SourceField != field.ID {
			continue
		}
		fieldContract, _ := fieldContractByID(contract, field.ID)
		create, update := clientRelationInputs(field, fieldContract, model, contract, relations)
		for _, local := range relation.LocalFields {
			if create {
				createFields[local] = true
			}
			if update {
				updateFields[local] = true
			}
		}
	}
	return createFields, updateFields, nil
}

func modelInputCapabilities(model ir.ModelDeclIR, contract ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR) (create, update, updateMany bool) {
	return modelInputCapabilitiesWithout(model, contract, nil, relations)
}

// modelInputCapabilitiesWithout reports whether a GraphQL create, update and
// updateMany input of model, without the excluded fields, has any client
// field. A relation field counts when the owner's client rule allows it any
// action in that parent input.
func modelInputCapabilitiesWithout(model ir.ModelDeclIR, contract ir.ModelContractIR, excluded []ir.FieldID, relations map[ir.RelationID]ir.RelationIR) (create, update, updateMany bool) {
	for _, field := range model.Fields {
		if containsFieldID(excluded, field.ID) {
			continue
		}
		fc, ok := fieldContractByID(contract, field.ID)
		if !ok {
			continue
		}
		if field.Scalar != nil {
			if hidden(fc.Modes) || notCallerWritable(fc.Modes) {
				continue
			}
			if model.OptimisticConcurrency != nil && field.ID == *model.OptimisticConcurrency {
				continue
			}
			if field.Scalar.DatabaseReadOnly || field.Scalar.Generation != nil {
				continue
			}
			if !hookOwnedCreateField(contract, field.ID) {
				create = true
			}
			if !ir.HasMode(fc.Modes, ir.ModeImmutable) {
				update, updateMany = true, true
			}
			continue
		}
		if field.Relation != nil {
			relationCreate, relationUpdate := clientRelationInputs(field, fc, model, contract, relations)
			create = create || relationCreate
			update = update || relationUpdate
		}
	}
	if model.OptimisticConcurrency != nil {
		updateMany = false
	}
	return create, update, updateMany
}

// clientRelationInputs reports whether the relation field offers clients any
// nested write action in the create and in the update input of its model. A
// relation whose correlation fields hooks own at create offers nothing there,
// and a model without relation updates offers nothing in its update input, so
// its correlation fields stay ordinary update fields.
func clientRelationInputs(field ir.FieldIR, fieldContract ir.FieldContractIR, model ir.ModelDeclIR, contract ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR) (create, update bool) {
	rule := fieldContract.RelationWriteRule()
	create = rule.Allowed(ir.AudienceClient, ir.ParentCreate).Any() && !hookOwnedCreateRelation(field, model, contract, relations)
	update = offersRelationUpdates(model) && rule.Allowed(ir.AudienceClient, ir.ParentUpdate).Any()
	return create, update
}

// offersRelationUpdates reports whether the update input of model may carry
// nested relation writes. A model with optimistic concurrency offers none,
// because nested relation writes carry no per-row expectation; its update is
// guarded by one expected version instead.
func offersRelationUpdates(model ir.ModelDeclIR) bool {
	return model.OptimisticConcurrency == nil
}

func hookOwnedCreateField(contract ir.ModelContractIR, field ir.FieldID) bool {
	return containsFieldID(contract.HookOwnedCreateFields, field)
}

func hookOwnedCreateRelation(field ir.FieldIR, model ir.ModelDeclIR, contract ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR) bool {
	if field.Relation == nil || field.Relation.Role != ir.RelationSource || field.Relation.Kind != ir.RelationBelongsTo {
		return false
	}
	relation, ok := relations[field.Relation.RelationID]
	if !ok || relation.SourceModel != model.ID || relation.SourceField != field.ID || len(relation.LocalFields) == 0 {
		return false
	}
	for _, local := range relation.LocalFields {
		if !hookOwnedCreateField(contract, local) {
			return false
		}
	}
	return true
}

func declarationOrder(fields []ir.FieldIR) []ir.FieldIR {
	ordered := append([]ir.FieldIR(nil), fields...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].DeclarationOrder != ordered[j].DeclarationOrder {
			return ordered[i].DeclarationOrder < ordered[j].DeclarationOrder
		}
		return ordered[i].ID < ordered[j].ID
	})
	return ordered
}
