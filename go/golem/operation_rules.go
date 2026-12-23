package golem

import (
	"fmt"
	"reflect"
	"runtime"
	"slices"
)

// OperationID identifies one generated custom mutation resolver or transaction
// operation. It is comparable and carries no capability of its own.
type OperationID struct{ entry uintptr }

type operationReference struct {
	entry uintptr
	name  string
}

func operationReferenceOf(resolver any) operationReference {
	value := reflect.ValueOf(resolver)
	if !value.IsValid() {
		return operationReference{name: "nil value"}
	}
	if value.Kind() != reflect.Func {
		return operationReference{name: fmt.Sprintf("%T value", resolver)}
	}
	if value.IsNil() {
		return operationReference{name: fmt.Sprintf("nil %T", resolver)}
	}
	entry := value.Pointer()
	name := fmt.Sprintf("%T", resolver)
	if function := runtime.FuncForPC(entry); function != nil {
		name = function.Name()
	}
	return operationReference{entry: entry, name: name}
}

// OperationRules records grants that apply only while the named custom
// mutation or transaction operation is running. It offers no Cannot verbs: an
// operation never adds a denial.
type OperationRules[M any] struct {
	rules     *Rules[M]
	operation operationReference
}

// Within scopes the grants recorded through the returned value to one
// operation: resolver must be a generated custom mutation (golem.Mutation) or
// transaction operation (golem.TxOperation), and CanCount and CanAggregate
// require a transaction operation. The grants apply only while that operation
// runs. Inside it, a write is allowed when a Within grant covering it allows it
// or when the caller's own policy allows it; every other write, including one
// to a field a Within field grant does not name, is decided by the caller's
// policy alone. Field modes such as readonly, system and immutable still bind,
// and Within grants never widen row reads. Naming any other function fails the
// build of that model's policy, and each call that needs it is refused with
// UNAUTHENTICATED.
func Within[M, R any](rules *Rules[M], resolver R) *OperationRules[M] {
	return &OperationRules[M]{rules: rules, operation: operationReferenceOf(resolver)}
}

// CanCreate allows the operation to create rows of M that match value, covering
// every field of those rows.
func (rules *OperationRules[M]) CanCreate(value Predicate[M]) {
	rules.appendModelGrant(frozenActionCreate, value)
}

// CanUpdate allows the operation to update rows of M that match value, covering
// every field of those rows.
func (rules *OperationRules[M]) CanUpdate(value Predicate[M]) {
	rules.appendModelGrant(frozenActionUpdate, value)
}

// CanDelete allows the operation to delete rows of M that match value.
func (rules *OperationRules[M]) CanDelete(value Predicate[M]) {
	rules.appendModelGrant(frozenActionDelete, value)
}

// CanCreateFields allows the operation to set the named fields when creating
// rows that match value. Other fields stay under the caller's own policy.
func (rules *OperationRules[M]) CanCreateFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldGrant(frozenActionCreate, value, first, rest)
}

// CanUpdateFields allows the operation to update the named fields on rows that
// match value. Other fields stay under the caller's own policy.
func (rules *OperationRules[M]) CanUpdateFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldGrant(frozenActionUpdate, value, first, rest)
}

// CanCount widens Count and Aggregate on the operation's transaction to also
// cover rows of M that match value. It widens rows only: a filter or measure on
// a field is still judged by the caller's own field policy. It never applies to
// finds, includes, GroupBy, events, writes or link checks, and a base Cannot
// rule does not narrow it. The operation must be a generated transaction
// operation; any other function fails the policy build.
func (rules *OperationRules[M]) CanCount(value Predicate[M]) {
	operation := rules.operation
	rules.rules.appendRule(ruleBuilder{action: frozenActionRead, effect: frozenEffectGrant, condition: value.node, operation: &operation, aggregate: true})
}

// CanAggregate is CanCount that also lets the named fields be filtered on and
// measured over the granted rows. Naming a field discloses its values over those
// rows, so name only the fields the operation must aggregate. The operation must
// be a generated transaction operation; any other function fails the policy
// build.
func (rules *OperationRules[M]) CanAggregate(value Predicate[M], first Field[M], rest ...Field[M]) {
	operation := rules.operation
	rules.rules.appendRule(ruleBuilder{action: frozenActionRead, effect: frozenEffectGrant, condition: value.node, fields: ruleFieldIdentities(first, rest), operation: &operation, aggregate: true})
}

func (rules *OperationRules[M]) appendModelGrant(action FrozenAction, value Predicate[M]) {
	operation := rules.operation
	rules.rules.appendRule(ruleBuilder{action: action, effect: frozenEffectGrant, condition: value.node, operation: &operation})
}

func (rules *OperationRules[M]) appendFieldGrant(action FrozenAction, value Predicate[M], first Field[M], rest []Field[M]) {
	operation := rules.operation
	rules.rules.appendRule(ruleBuilder{action: action, effect: frozenEffectGrant, condition: value.node, fields: ruleFieldIdentities(first, rest), operation: &operation})
}

type frozenOperationRules struct {
	reference operationReference
	builders  []ruleBuilder
	rules     []frozenRule
}

func mergeOperationPolicy(base FrozenPolicy, operation frozenOperationRules) (FrozenPolicy, error) {
	rules := make([]frozenRule, 0, len(base.rules)+len(operation.rules))
	for _, rule := range base.rules {
		rules = append(rules, cloneFrozenRule(rule))
	}
	for _, rule := range operation.rules {
		merged := cloneFrozenRule(rule)
		merged.position = uint32(len(rules))
		rules = append(rules, merged)
	}
	canonical, err := encodeFrozenFactPolicy(base.model, rules, base.scope, base.facts, base.scopeBinding)
	if err != nil {
		return FrozenPolicy{}, err
	}
	return FrozenPolicy{model: base.model, rules: rules, canonical: canonical, scope: base.scope, facts: base.facts, scopeBinding: base.scopeBinding}, nil
}

// GeneratedOperation is one generated custom mutation or transaction operation
// registration: the function identity Within grants name, and its contract
// extension identity.
type GeneratedOperation struct {
	reference   operationReference
	extensionID string
	kind        generatedOperationKind
}

type generatedOperationKind uint8

const (
	generatedCustomMutation generatedOperationKind = iota + 1
	generatedTxOperation
)

// GeneratedCustomMutationOperation registers resolver as the custom mutation
// with the given contract extension identity.
func GeneratedCustomMutationOperation[R any](extensionID string, resolver R) GeneratedOperation {
	return GeneratedOperation{reference: operationReferenceOf(resolver), extensionID: extensionID, kind: generatedCustomMutation}
}

// GeneratedTxOperation registers operation as the transaction operation with the
// given contract extension identity. It is called by generated code;
// applications do not call it directly.
func GeneratedTxOperation[O any](extensionID string, operation O) GeneratedOperation {
	return GeneratedOperation{reference: operationReferenceOf(operation), extensionID: extensionID, kind: generatedTxOperation}
}

type generatedOperation struct {
	name        string
	extensionID string
	kind        generatedOperationKind
}

// GeneratedApplicationOperations attaches the generated custom mutation and
// transaction operation table to stamped application bindings. Only a
// registered resolver can scope a Within grant or enter an operation.
func GeneratedApplicationOperations[A any](bindings ApplicationBindings[A], operations ...GeneratedOperation) (ApplicationBindings[A], error) {
	if bindings.generation == (SchemaDigest{}) {
		return ApplicationBindings[A]{}, fmt.Errorf("generated operations: application bindings are unstamped")
	}
	table := make(map[uintptr]generatedOperation, len(operations))
	identities := make(map[string]struct{}, len(operations))
	for index, operation := range operations {
		if operation.reference.entry == 0 || operation.extensionID == "" {
			return ApplicationBindings[A]{}, fmt.Errorf("generated operations: operation %d has no resolver function or extension identity", index)
		}
		if operation.kind != generatedCustomMutation && operation.kind != generatedTxOperation {
			return ApplicationBindings[A]{}, fmt.Errorf("generated operations: operation %d has no operation kind", index)
		}
		if _, page := bindings.pages[operation.reference.entry]; page {
			return ApplicationBindings[A]{}, fmt.Errorf("generated page query cannot also be a mutation or transaction operation")
		}
		if _, duplicate := table[operation.reference.entry]; duplicate {
			return ApplicationBindings[A]{}, fmt.Errorf("generated operations: resolver %s is registered twice", operation.reference.name)
		}
		if _, duplicate := identities[operation.extensionID]; duplicate {
			return ApplicationBindings[A]{}, fmt.Errorf("generated operations: extension %s is registered twice", operation.extensionID)
		}
		identities[operation.extensionID] = struct{}{}
		table[operation.reference.entry] = generatedOperation{name: operation.reference.name, extensionID: operation.extensionID, kind: operation.kind}
	}
	result := bindings
	result.packages = append([]PackageBindings[A](nil), bindings.packages...)
	result.operations = table
	return result, nil
}

// Operation reports the identity of resolver when it is a generated custom
// mutation of these bindings.
func (bindings ApplicationBindings[A]) Operation(resolver any) (OperationID, bool) {
	return bindings.operationOfKind(resolver, generatedCustomMutation)
}

// TxOperation reports the identity of operation when it is a generated
// transaction operation of these bindings.
func (bindings ApplicationBindings[A]) TxOperation(operation any) (OperationID, bool) {
	return bindings.operationOfKind(operation, generatedTxOperation)
}

func (bindings ApplicationBindings[A]) operationOfKind(resolver any, kind generatedOperationKind) (OperationID, bool) {
	reference := operationReferenceOf(resolver)
	if reference.entry == 0 {
		return OperationID{}, false
	}
	if registered, ok := bindings.operations[reference.entry]; !ok || registered.kind != kind {
		return OperationID{}, false
	}
	return OperationID{entry: reference.entry}, true
}

// Operations lists every operation that carries Within grants in this set.
func (set GeneratedPolicySet) Operations() []OperationID {
	result := make([]OperationID, 0, len(set.operations))
	for operation := range set.operations {
		result = append(result, operation)
	}
	slices.SortFunc(result, func(left, right OperationID) int {
		switch {
		case left.entry < right.entry:
			return -1
		case left.entry > right.entry:
			return 1
		default:
			return 0
		}
	})
	return result
}

// OperationPolicies returns, for each model that carries Within grants for
// operation, the caller policy followed by those grants. Models without such
// grants are absent and keep their caller policy.
func (set GeneratedPolicySet) OperationPolicies(operation OperationID) []FrozenPolicy {
	source := set.operations[operation]
	result := make([]FrozenPolicy, len(source))
	for index, policy := range source {
		result[index] = FrozenPolicy{model: policy.model, rules: make([]frozenRule, len(policy.rules)), canonical: append([]byte(nil), policy.canonical...), scope: policy.scope, scopeBinding: policy.scopeBinding, facts: append([]frozenFact(nil), policy.facts...)}
		for ruleIndex, rule := range policy.rules {
			result[index].rules[ruleIndex] = cloneFrozenRule(rule)
		}
	}
	return result
}

// GeneratedAggregatePolicies returns, for each transaction operation that holds
// CanCount or CanAggregate grants in policy, the policy followed by those
// grants. It fails when a grant names a function that is not a generated
// transaction operation. It is called by the Golem runtime; applications do not
// call it directly.
func GeneratedAggregatePolicies[A any](bindings ApplicationBindings[A], policy FrozenPolicy) (map[OperationID]FrozenPolicy, error) {
	grouped, err := buildAggregatePolicies(bindings, []FrozenPolicy{policy})
	if err != nil {
		return nil, err
	}
	result := make(map[OperationID]FrozenPolicy, len(grouped))
	for operation, merged := range grouped {
		result[operation] = merged[0]
	}
	return result, nil
}

func buildAggregatePolicies[A any](bindings ApplicationBindings[A], policies []FrozenPolicy) (map[OperationID][]FrozenPolicy, error) {
	result := make(map[OperationID][]FrozenPolicy)
	for _, policy := range policies {
		for _, operation := range policy.aggregates {
			registered, present := bindings.operations[operation.reference.entry]
			if operation.reference.entry == 0 || !present || registered.kind != generatedTxOperation {
				return nil, fmt.Errorf("generated policy set: model %x grants Within(%s).CanCount or CanAggregate, which is not a generated transaction operation", policy.model, operation.reference.name)
			}
			merged, err := mergeOperationPolicy(policy, operation)
			if err != nil {
				return nil, fmt.Errorf("generated policy set: model %x Within(%s) aggregates: %w", policy.model, operation.reference.name, err)
			}
			identity := OperationID{entry: operation.reference.entry}
			result[identity] = append(result[identity], merged)
		}
	}
	return result, nil
}

func buildOperationPolicies[A any](bindings ApplicationBindings[A], policies []FrozenPolicy) (map[OperationID][]FrozenPolicy, error) {
	result := make(map[OperationID][]FrozenPolicy)
	for _, policy := range policies {
		for _, operation := range policy.operations {
			if _, registered := bindings.operations[operation.reference.entry]; operation.reference.entry == 0 || !registered {
				return nil, fmt.Errorf("generated policy set: model %x grants Within(%s), which is not a generated custom mutation or transaction operation", policy.model, operation.reference.name)
			}
			merged, err := mergeOperationPolicy(policy, operation)
			if err != nil {
				return nil, fmt.Errorf("generated policy set: model %x Within(%s): %w", policy.model, operation.reference.name, err)
			}
			identity := OperationID{entry: operation.reference.entry}
			result[identity] = append(result[identity], merged)
		}
	}
	return result, nil
}
