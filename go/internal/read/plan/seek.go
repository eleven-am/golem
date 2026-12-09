package plan

import (
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

func validateSeekOrder(model policyir.ModelID, seek readir.Seek, orders []readir.Order) error {
	components := seek.Components()
	if len(orders) == 0 || len(components) != len(orders) {
		return fail(CodeInput, model, policyir.FieldID{}, "seek boundary must cover the complete effective order including primary-key tie-breakers", nil)
	}
	fields := make(map[policyir.FieldID]bool, len(components))
	for _, component := range components {
		fields[component.FieldID()] = true
	}
	for _, order := range orders {
		if !fields[order.FieldID()] {
			return fail(CodeInput, model, order.FieldID(), "seek boundary is missing an effective order field", nil)
		}
	}
	return nil
}
