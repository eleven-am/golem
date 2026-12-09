package ir

import (
	"fmt"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

type Seek struct{ predicate policyir.Condition }

type SeekComponent struct {
	field policyir.FieldID
	value policyir.Value
	null  bool
}

func (component SeekComponent) FieldID() policyir.FieldID { return component.field }
func (component SeekComponent) Value() (policyir.Value, bool) {
	return component.value, !component.null
}
func (seek Seek) Predicate() policyir.Condition { return seek.predicate }

func NewSeek(predicate policyir.Condition) (Seek, error) {
	if predicate.ModelID() == (policyir.ModelID{}) {
		return Seek{}, fmt.Errorf("P3_READ_IR_SEEK: model is required")
	}
	components, err := seekComponents(predicate)
	if err != nil || len(components) == 0 {
		return Seek{}, fmt.Errorf("P3_READ_IR_SEEK: exact nonempty boundary is required: %v", err)
	}
	seen := make(map[policyir.FieldID]bool, len(components))
	for _, component := range components {
		if seen[component.field] {
			return Seek{}, fmt.Errorf("P3_READ_IR_SEEK: boundary field is repeated")
		}
		seen[component.field] = true
	}
	return Seek{predicate: predicate}, nil
}

func (seek Seek) Components() []SeekComponent {
	components, _ := seekComponents(seek.predicate)
	return components
}

func seekComponents(condition policyir.Condition) ([]SeekComponent, error) {
	if condition.Kind() == policyir.ConditionLogical {
		operator, children, _ := condition.Logical()
		if operator != policyir.LogicalAnd || len(children) == 0 {
			return nil, fmt.Errorf("boundary must be a conjunction")
		}
		var result []SeekComponent
		for _, child := range children {
			components, err := seekComponents(child)
			if err != nil {
				return nil, err
			}
			result = append(result, components...)
		}
		return result, nil
	}
	mode, hasMode := condition.Mode()
	if !hasMode || mode != policyir.ComparisonSensitive {
		return nil, fmt.Errorf("boundary requires the order field comparison mode")
	}
	field, hasField := condition.Field()
	operator, _ := condition.Operator()
	operand, _ := condition.Operand()
	if condition.Kind() != policyir.ConditionScalar || !hasField || field == (policyir.FieldID{}) {
		return nil, fmt.Errorf("boundary must contain scalar fields")
	}
	if operator == policyir.OperatorIsNull && operand.Kind() == policyir.OperandNone {
		return []SeekComponent{{field: field, null: true}}, nil
	}
	value, present := operand.One()
	if operator != policyir.OperatorEqual || !present {
		return nil, fmt.Errorf("boundary requires equality or explicit null")
	}
	return []SeekComponent{{field: field, value: value}}, nil
}
