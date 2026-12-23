package golem

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/invalidationcontract"
)

// InvalidationOption declares an operation-owned observation dependency. The
// compiler accepts these options on Query and PageQuery, never Mutation.
type InvalidationOption interface {
	CustomOption
	PageOption
}

type invalidationOption struct{}

func (invalidationOption) customOption() {}
func (invalidationOption) pageOption()   {}

// InvalidateRows observes activity on caller-readable source rows. Binder must
// be func(context.Context, Actor, Args) (Predicate[M], error); its predicate
// narrows ordinary caller authorization and never grants access.
func InvalidateRows[M any](_ string, _ any, _ Field[M], _ ...Field[M]) InvalidationOption {
	return invalidationOption{}
}

// InvalidateFacts observes declared policy facts under their existing actor
// scope. Binder must return BoundFactScope[M] for the named scope template;
// runtime requires exact equality with the active policy's bound scope.
func InvalidateFacts[M any](_ string, _ string, _ any, _ string, _ ...string) InvalidationOption {
	return invalidationOption{}
}

// InvalidationStream carries no rows, identities or data packets. Wait blocks
// until an authorized invalidation, revocation, failure or cancellation ends it.
type InvalidationStream interface {
	Wait(context.Context) error
	Close() error
}

// RuntimeInvalidationDependency is the immutable generated-binding result.
// Freezing this value grants no observation authority; runtime validates it
// against the registered dependency and the freshly admitted actor policy.
type RuntimeInvalidationDependency struct {
	kind         string
	model        ModelID
	predicate    FrozenPredicate
	scopeBinding *frozenTemplateBinding
}

// Kind returns the dependency kind: readable rows or policy facts.
func (value RuntimeInvalidationDependency) Kind() string { return value.kind }

// ModelID returns the observed model.
func (value RuntimeInvalidationDependency) ModelID() ModelID { return value.model }

// Predicate returns the frozen row predicate. The second result is true only for
// a readable-rows dependency.
func (value RuntimeInvalidationDependency) Predicate() (FrozenPredicate, bool) {
	return value.predicate, value.kind == invalidationcontract.ReadableRows
}

// FactScope returns the frozen fact-scope predicate and its template binding.
// The last result is true only for a policy-facts dependency.
func (value RuntimeInvalidationDependency) FactScope() (FrozenPredicate, FrozenTemplateBindingView, bool) {
	if value.kind != invalidationcontract.PolicyFacts || value.scopeBinding == nil {
		return FrozenPredicate{}, nil, false
	}
	return value.predicate, frozenTemplateBindingView{binding: value.scopeBinding}, true
}

// RuntimeInvalidationRowsValue freezes predicate into a readable-rows dependency
// on model M, failing when the predicate cannot be frozen. It is called through
// generated invalidation bindings; applications do not call it directly.
func RuntimeInvalidationRowsValue[M any](descriptor ModelDescriptor[M], predicate Predicate[M]) (RuntimeInvalidationDependency, error) {
	frozen, err := predicate.Freeze(descriptor)
	if err != nil {
		return RuntimeInvalidationDependency{}, err
	}
	return RuntimeInvalidationDependency{kind: invalidationcontract.ReadableRows, model: descriptor.Metadata().ModelID(), predicate: frozen}, nil
}

// RuntimeInvalidationFactsValue freezes a generated fact scope into a
// policy-facts dependency on model M, failing when the scope is not generated or
// not positive. It is called through generated invalidation bindings;
// applications do not call it directly.
func RuntimeInvalidationFactsValue[M any](descriptor ModelDescriptor[M], scope BoundFactScope[M]) (RuntimeInvalidationDependency, error) {
	model := descriptor.Metadata().ModelID()
	if model == (ModelID{}) || scope.binding == nil {
		return RuntimeInvalidationDependency{}, fmt.Errorf("invalidation requires an explicit generated positive fact scope")
	}
	root, err := freezeFactDeclarationNode(scope.predicate.node)
	if err != nil {
		return RuntimeInvalidationDependency{}, err
	}
	if !positiveFactScope(scope.predicate.node, false) {
		return RuntimeInvalidationDependency{}, fmt.Errorf("invalidation requires a positive fact scope")
	}
	canonical, err := encodeFrozenPredicate(model, root)
	if err != nil {
		return RuntimeInvalidationDependency{}, err
	}
	binding, err := freezeTemplateBinding(scope.binding, model, scopeBindingDomain)
	if err != nil {
		return RuntimeInvalidationDependency{}, err
	}
	return RuntimeInvalidationDependency{kind: invalidationcontract.PolicyFacts, model: model, predicate: FrozenPredicate{rootModel: model, root: root, canonical: canonical}, scopeBinding: binding}, nil
}

// RuntimeInvalidationBindingIdentity identifies one invalidation binder: its
// custom operation, its dependency and the binder function's name.
type RuntimeInvalidationBindingIdentity struct {
	OperationID  string
	DependencyID string
	BinderName   string
}

// GeneratedInvalidationBinding is one registered invalidation binder for actor
// type A, which turns an actor and an operation's arguments into a
// RuntimeInvalidationDependency. Generated code builds it; applications do not
// build it directly.
type GeneratedInvalidationBinding[A any] struct {
	identity  RuntimeInvalidationBindingIdentity
	reference operationReference
	bind      func(context.Context, A, map[string]any) (RuntimeInvalidationDependency, error)
}

// GeneratedInvalidationBinder builds the binding of one operation dependency.
// binder is the application's binder function and serves as its identity; bind
// produces the dependency. It fails when an identity is empty, binder is not a
// function, or bind is nil. It is called by generated code; applications do not
// call it directly.
func GeneratedInvalidationBinder[A any](operationID, dependencyID string, binder any, bind func(context.Context, A, map[string]any) (RuntimeInvalidationDependency, error)) (GeneratedInvalidationBinding[A], error) {
	reference := operationReferenceOf(binder)
	if operationID == "" || dependencyID == "" || reference.entry == 0 || bind == nil {
		return GeneratedInvalidationBinding[A]{}, fmt.Errorf("invalidation binding requires operation, dependency and named binder identities")
	}
	return GeneratedInvalidationBinding[A]{identity: RuntimeInvalidationBindingIdentity{OperationID: operationID, DependencyID: dependencyID, BinderName: reference.name}, reference: reference, bind: bind}, nil
}

// Identity returns the binding's operation, dependency and binder name.
func (binding GeneratedInvalidationBinding[A]) Identity() RuntimeInvalidationBindingIdentity {
	return binding.identity
}

// Bind runs the binder for actor and the operation's own arguments, failing when
// the binding is unavailable or the binder fails.
func (binding GeneratedInvalidationBinding[A]) Bind(ctx context.Context, actor A, ownedArguments map[string]any) (RuntimeInvalidationDependency, error) {
	if binding.reference.entry == 0 || binding.bind == nil {
		return RuntimeInvalidationDependency{}, fmt.Errorf("invalidation binding is unavailable")
	}
	return binding.bind(ctx, actor, ownedArguments)
}

type invalidationBindingKey struct{ operation, dependency string }

// GeneratedApplicationInvalidations attaches invalidation bindings to stamped
// application bindings. It fails for unstamped bindings, an incomplete entry, a
// repeated operation and dependency pair, or an operation with more dependencies
// than allowed. It is called by generated code; applications do not call it
// directly.
func GeneratedApplicationInvalidations[A any](bindings ApplicationBindings[A], entries ...GeneratedInvalidationBinding[A]) (ApplicationBindings[A], error) {
	if bindings.generation == (SchemaDigest{}) {
		return ApplicationBindings[A]{}, fmt.Errorf("generated invalidation bindings are unstamped")
	}
	table := make(map[invalidationBindingKey]GeneratedInvalidationBinding[A], len(entries))
	counts := map[string]int{}
	for _, entry := range entries {
		id := entry.identity
		key := invalidationBindingKey{id.OperationID, id.DependencyID}
		if id.OperationID == "" || id.DependencyID == "" || id.BinderName != entry.reference.name || entry.reference.entry == 0 || entry.bind == nil {
			return ApplicationBindings[A]{}, fmt.Errorf("generated invalidation binding is incomplete")
		}
		if _, exists := table[key]; exists {
			return ApplicationBindings[A]{}, fmt.Errorf("generated invalidation binding repeats an operation/dependency pair")
		}
		counts[id.OperationID]++
		if counts[id.OperationID] > invalidationcontract.MaxDependencies {
			return ApplicationBindings[A]{}, fmt.Errorf("generated invalidation dependency inventory exceeds its bound")
		}
		table[key] = entry
	}
	result := bindings
	result.invalidations = table
	return result, nil
}

// Invalidation returns the binding registered for an operation and dependency,
// and whether one exists.
func (bindings ApplicationBindings[A]) Invalidation(operationID, dependencyID string) (GeneratedInvalidationBinding[A], bool) {
	entry, present := bindings.invalidations[invalidationBindingKey{operationID, dependencyID}]
	return entry, present
}

// InvalidationInventory lists the identity of every registered invalidation
// binding, sorted by operation and then dependency.
func (bindings ApplicationBindings[A]) InvalidationInventory() []RuntimeInvalidationBindingIdentity {
	result := make([]RuntimeInvalidationBindingIdentity, 0, len(bindings.invalidations))
	for _, entry := range bindings.invalidations {
		result = append(result, entry.identity)
	}
	slices.SortFunc(result, func(a, b RuntimeInvalidationBindingIdentity) int {
		if order := strings.Compare(a.OperationID, b.OperationID); order != 0 {
			return order
		}
		return strings.Compare(a.DependencyID, b.DependencyID)
	})
	return result
}
