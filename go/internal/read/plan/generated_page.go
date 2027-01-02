package plan

import (
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/policy/classify"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

// CheckGeneratedPageOrder requires every externally visible order component to
// be readable for every row admitted by the base caller policy. The
// caller filter cannot discharge a field condition. Caller still enforces the ordinary
// order and row policies when it builds the actual read plan.
func CheckGeneratedPageOrder(registry *schema.Registry, policies PolicySet, model policyir.ModelID, orders []readir.Order) error {
	if registry == nil || policies == nil {
		return fail(CodePolicy, model, policyir.FieldID{}, "page order requires a caller policy", nil)
	}
	policy, ok := policies.Policy(model)
	if !ok {
		return fail(CodePolicy, model, policyir.FieldID{}, "page order policy is unavailable", nil)
	}
	fields := make([]policyir.FieldID, 0, len(orders))
	for _, order := range orders {
		fields = append(fields, order.FieldID())
	}
	request, err := classify.NewRequest(registry, policy, model, fields, classify.UseProjection, policyir.ActionRead)
	if err != nil {
		return classificationFailure(model, policyir.FieldID{}, "page order classification request failed", err)
	}
	disclosure, err := classify.Fields(request)
	if err != nil {
		return classificationFailure(model, policyir.FieldID{}, "page order classification failed", err)
	}
	for _, field := range disclosure.Classifications() {
		if field.Access() == classify.AccessNever || field.Access() == classify.AccessConditional && !field.DischargedByConstraint() {
			return failReason(CodeField, golem.ReasonFieldNotReadable, model, field.FieldID(), "a page order field must be unconditionally readable")
		}
	}
	return nil
}
