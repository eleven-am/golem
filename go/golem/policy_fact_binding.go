package golem

// BoundFact is a generated physical predicate with a static capture inventory.
// It has no caller predicate or selection methods. BindFact creates a reference
// owned by the receiving policy, after which ordinary policy algebra applies.
type BoundFact[M any] struct {
	name      string
	predicate Predicate[M]
	binding   *frozenTemplateBinding
}

// GeneratedBoundFact builds the fact named name from a registered fact
// template of model, with its physical predicate and arguments. It is called
// by generated code; applications do not call it directly.
func GeneratedBoundFact[M any](model ModelID, templateID string, fingerprint SchemaDigest, name string, predicate Predicate[M], arguments ...TemplateArgument) BoundFact[M] {
	return BoundFact[M]{name: name, predicate: predicate, binding: generatedTemplateBinding(model, templateID, fingerprint, arguments)}
}

// BindFact adds fact to this rules builder and returns a policy-only reference
// to it for use in this builder's rules. The reference cannot be used in a
// caller's read or by another rules builder. A policy with bound facts also
// needs a scope bound with BindFactScope, or Freeze fails.
func (rules *Rules[M]) BindFact(fact BoundFact[M]) Predicate[M] {
	rules.state.mu.Lock()
	defer rules.state.mu.Unlock()
	rules.state.facts = append(rules.state.facts, factBuilder{name: fact.name, body: fact.predicate.node, binding: fact.binding})
	return Predicate[M]{node: &predicateNode{kind: FrozenConditionFactReference, factName: fact.name, factOwner: &rules.state, operand: noOperand()}}
}
