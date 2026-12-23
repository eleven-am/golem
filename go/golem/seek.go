package golem

import "fmt"

// SeekComponent is one field of a SeekAfter boundary, created by SeekValue or
// SeekNull.
type SeekComponent[M any] struct {
	field   FieldID
	operand frozenOperand
	_       func() M
}

// SeekValue returns a boundary component holding value for field. A nil field
// gives a zero component, which makes the read fail.
func SeekValue[M any, V EqualValue](field ScalarColumn[M, V], value V) SeekComponent[M] {
	if field == nil {
		return SeekComponent[M]{}
	}
	return SeekComponent[M]{field: field.fieldIdentity(), operand: scalarOperand(value)}
}

// SeekNull returns a boundary component stating that the nullable field is null
// at the boundary. A nil field gives a zero component, which makes the read
// fail.
func SeekNull[M any, V EqualValue](field ScalarColumn[M, V]) SeekComponent[M] {
	if field == nil {
		return SeekComponent[M]{}
	}
	return SeekComponent[M]{field: field.fieldIdentity(), operand: noOperand()}
}

// SeekAfter returns a read option that selects rows strictly after the boundary
// given by components, compared in the read's effective order. Supply exactly
// one component for each effective order field, including the primary-key
// tie-breakers golem adds; a zero or repeated field makes the read fail. It works
// with FindMany and FindFirst, including relation reads, and cannot be combined
// with Cursor, Skip, Distinct, a negative Take, counts or semantic search. The
// boundary is application data: it is not authenticated and does not freeze
// changing rows.
func SeekAfter[M any](components ...SeekComponent[M]) ReadOption[M] {
	owned := make([]SeekComponent[M], len(components))
	for index, component := range components {
		owned[index] = SeekComponent[M]{field: component.field, operand: cloneFrozenOperand(component.operand)}
	}
	return readOptionValue[M]{node: readOptionNode{kind: readOptionSeek, freezePredicate: func(model ModelID) (FrozenPredicate, error) {
		return freezeSeekComponents(model, owned)
	}}}
}

func freezeSeekComponents[M any](model ModelID, components []SeekComponent[M]) (FrozenPredicate, error) {
	seen := make(map[FieldID]bool, len(components))
	predicates := make([]Predicate[M], len(components))
	for index, component := range components {
		if component.field == (FieldID{}) || seen[component.field] {
			return FrozenPredicate{}, fmt.Errorf("seek boundary has a zero or repeated field")
		}
		seen[component.field] = true
		operator := frozenOperatorEq
		if component.operand.kind == FrozenOperandNone {
			operator = frozenOperatorIsNull
		}
		predicates[index] = predicateScalar[M](component.field, operator, component.operand)
	}
	return And(predicates...).freezeForModel(model)
}

func validateFrozenSeek(predicate FrozenPredicate) error {
	seen := make(map[FieldID]bool)
	if err := validateFrozenSeekNode(predicate.root, seen); err != nil {
		return err
	}
	if len(seen) == 0 {
		return fmt.Errorf("seek boundary is empty")
	}
	return nil
}

func validateFrozenSeekNode(node *frozenCondition, seen map[FieldID]bool) error {
	if node == nil {
		return fmt.Errorf("seek boundary is absent")
	}
	if node.kind == FrozenConditionLogical && node.operator == FrozenOperatorAnd && len(node.children) > 0 {
		for _, child := range node.children {
			if err := validateFrozenSeekNode(child, seen); err != nil {
				return err
			}
		}
		return nil
	}
	validValue := node.operator == frozenOperatorEq && node.operand.kind == FrozenOperandOne
	validNull := node.operator == frozenOperatorIsNull && node.operand.kind == FrozenOperandNone
	if node.mode != FrozenComparisonSensitive || node.kind != FrozenConditionScalar || node.field == (FieldID{}) || seen[node.field] || (!validValue && !validNull) {
		return fmt.Errorf("seek boundary requires one exact value or explicit null per field")
	}
	seen[node.field] = true
	return nil
}
