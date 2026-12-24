package ir

import "fmt"

// RelationRequired reports whether a to-one relation field of model must
// always reference a row: exactly when every local key field of its relation
// is non-null, or when the relation declares no local fields. A to-many field
// is never required. It fails when the relation, its key-owning model or a
// local scalar field is absent, or when the local fields mix nullability.
func RelationRequired(field FieldIR, model ModelDeclIR, models map[ModelID]ModelDeclIR, relations map[RelationID]RelationIR) (bool, error) {
	if field.Relation == nil || field.Relation.Kind == RelationHasMany {
		return false, nil
	}
	relation, ok := relations[field.Relation.RelationID]
	if !ok {
		return false, fmt.Errorf("relation %s is absent", field.Relation.RelationID)
	}
	if len(relation.LocalFields) == 0 {
		return true, nil
	}
	ownerID := model.ID
	if field.Relation.Role == RelationInverse {
		ownerID = relation.SourceModel
	}
	owner, ok := models[ownerID]
	if !ok {
		return false, fmt.Errorf("relation %s key owner model %s is absent", relation.ID, ownerID)
	}
	ownerFields := make(map[FieldID]FieldIR, len(owner.Fields))
	for _, candidate := range owner.Fields {
		ownerFields[candidate.ID] = candidate
	}
	nullable, required := false, false
	for _, id := range relation.LocalFields {
		local, exists := ownerFields[id]
		if !exists || local.Scalar == nil {
			return false, fmt.Errorf("relation %s local field %s is unavailable or not scalar", relation.ID, id)
		}
		if local.Scalar.Nullable {
			nullable = true
		} else {
			required = true
		}
	}
	if nullable && required {
		return false, fmt.Errorf("relation %s has mixed local nullability", relation.ID)
	}
	return required, nil
}
