package golem

// AllColumns is the scalar and enum selection returned by a generated model's
// All method. Related rows and computed fields require explicit selections.
type AllColumns[M any] struct {
	fields  []FieldID
	invalid bool
	_       func(M)
}

// GeneratedAllColumns constructs an All selection for generated model code.
func GeneratedAllColumns[M any](columns ...Column[M]) AllColumns[M] {
	fields := make([]FieldID, len(columns))
	for i, column := range columns {
		if column == nil {
			return AllColumns[M]{invalid: true}
		}
		fields[i] = column.fieldIdentity()
	}
	return AllColumns[M]{fields: fields}
}

// Except returns a copy without the listed columns. An exclusion that is
// absent from this selection fails the eventual read with CodeBadUserInput.
func (all AllColumns[M]) Except(columns ...Column[M]) AllColumns[M] {
	if all.invalid || len(columns) == 0 {
		return all
	}
	excluded := make(map[FieldID]bool, len(columns))
	for _, column := range columns {
		if column == nil || excluded[column.fieldIdentity()] {
			return AllColumns[M]{invalid: true}
		}
		excluded[column.fieldIdentity()] = true
	}
	fields := make([]FieldID, 0, len(all.fields))
	for _, field := range all.fields {
		if excluded[field] {
			delete(excluded, field)
		} else {
			fields = append(fields, field)
		}
	}
	return AllColumns[M]{fields: fields, invalid: len(excluded) != 0}
}

func (all AllColumns[M]) readSelection(M) readSelectionNode {
	if all.invalid {
		return readSelectionNode{}
	}
	return readSelectionNode{kind: readSelectionColumnGroup, columns: all.fields}
}
