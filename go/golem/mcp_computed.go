package golem

// MCPComputedSelection is a compiler-only reference to a model's computed field.
type MCPComputedSelection[M, A any] struct{ _ func(M, A) }

// MCPComputedField names a computed field by its GraphQL name. M is the owning
// model and A is the resolver's exact argument type.
func MCPComputedField[M, A any](_ string) MCPComputedSelection[M, A] {
	return MCPComputedSelection[M, A]{}
}

// Select fixes the resolver arguments for the MCP document. Use a keyed literal
// with static values. Unset optional fields are omitted. Use NullInputValue for
// explicit null and InputValueOf for a present value such as false or zero.
// Use MCPResultField options for object results and MCPSelect for model rows.
func (MCPComputedSelection[M, A]) Select(_ A, _ ...mcpResultSelection) Selection[M] {
	return MCPComputedSelection[M, A]{}
}

func (MCPComputedSelection[M, A]) readSelection(M) readSelectionNode {
	return readSelectionNode{kind: readSelectionMCPComputed}
}

// MCPScalar supplies a textual scalar literal in a fixed computed MCP selection.
// T must be the resolver's UUID, Decimal, Date, Time, DateTime, or JSON Go type.
// The compiler validates the string constant with the GraphQL scalar codec.
func MCPScalar[T any](_ string) (zero T) { return zero }
