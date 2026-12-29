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
	update = model.OffersRelationUpdates() && rule.Allowed(ir.AudienceClient, ir.ParentUpdate).Any()
	return create, update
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

// CallerScalarInput describes how one persisted field participates in the
// existing client mutation shape. Correlation fields owned by a relation
// envelope are unavailable as direct input for that parent action.
type CallerScalarInput struct {
	Field          ir.FieldID
	Name           string
	Create         bool
	Update         bool
	UpdateMany     bool
	RequiredCreate bool
}

// CallerScalarInputs resolves direct scalar data fields for a model, including
// the required create fields that have no declared server source.
func CallerScalarInputs(logical ir.ModelIR, model ir.ModelDeclIR, contract ir.ModelContractIR) ([]CallerScalarInput, error) {
	relations := make(map[ir.RelationID]ir.RelationIR, len(logical.Relations))
	for _, relation := range logical.Relations {
		relations[relation.ID] = relation
	}
	relationCreate, relationUpdate, err := relationOwnedMutationFields(model, contract, relations, nil)
	if err != nil {
		return nil, err
	}
	identity := make(map[ir.FieldID]bool)
	if model.PrimaryKey != nil {
		for _, field := range model.PrimaryKey.Fields {
			identity[field] = true
		}
	}
	for _, key := range model.Uniques {
		for _, field := range key.Fields {
			identity[field] = true
		}
	}
	var result []CallerScalarInput
	for _, field := range declarationOrder(model.Fields) {
		scalar := field.Scalar
		if scalar == nil {
			continue
		}
		fc, exists := fieldContractByID(contract, field.ID)
		runtimeOwned := ir.IsRowVersionField(field) || scalar.Updated || scalar.DatabaseReadOnly || scalar.Generation != nil ||
			(model.OptimisticConcurrency != nil && field.ID == *model.OptimisticConcurrency)
		hookOwned := hookOwnedCreateField(contract, field.ID)
		writable := exists && !hidden(fc.Modes) && !notCallerWritable(fc.Modes) && !runtimeOwned
		updatable := writable && !ir.HasMode(fc.Modes, ir.ModeImmutable)
		name := fc.GraphQLName
		if name == "" {
			name = field.GoName
		}
		result = append(result, CallerScalarInput{
			Field:          field.ID,
			Name:           name,
			Create:         writable && !hookOwned && !relationCreate[field.ID],
			Update:         updatable && !relationUpdate[field.ID],
			UpdateMany:     updatable && !identity[field.ID] && model.OptimisticConcurrency == nil,
			RequiredCreate: !runtimeOwned && !hookOwned && !scalar.Nullable && scalar.Default == nil,
		})
	}
	return result, nil
}
