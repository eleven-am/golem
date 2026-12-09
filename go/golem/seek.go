package golem

import "fmt"

type SeekComponent[M any] struct {
	field   FieldID
	operand frozenOperand
	_       func() M
}

func SeekValue[M any, V EqualValue](field ScalarColumn[M, V], value V) SeekComponent[M] {
	if field == nil {
		return SeekComponent[M]{}
	}
	return SeekComponent[M]{field: field.fieldIdentity(), operand: scalarOperand(value)}
}

func SeekNull[M any, V EqualValue](field ScalarColumn[M, V]) SeekComponent[M] {
	if field == nil {
		return SeekComponent[M]{}
	}
	return SeekComponent[M]{field: field.fieldIdentity(), operand: noOperand()}
}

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
