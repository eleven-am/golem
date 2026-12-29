package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	"github.com/eleven-am/golem/go/observe"
)

var errCustomOperationPanicked = errors.New("P5_CUSTOM_OPERATION: resolver panicked")

// RunCallerOperation runs one generated custom mutation resolver as its
// operation. The resolver receives the same principal, execution and hooks as
// caller, with that resolver's Within grants added to the caller's policy; the
// grants end when the resolver returns or panics, and a caller retained past
// that point answers exactly as caller does. A resolver that is not a
// registered custom mutation is refused before anything is observed or run.
func RunCallerOperation[P, A, C, Args, R any](ctx context.Context, caller *Caller[P, A], resolver func(context.Context, C, Args) (R, error), wrap func(*Caller[P, A]) C, arguments Args) (R, error) {
	var zero R
	if resolver == nil || wrap == nil {
		return zero, fmt.Errorf("P5_CUSTOM_OPERATION: resolver and caller wrapper are required")
	}
	return runCallerOperation(ctx, caller, resolver, func(ctx context.Context, scoped *Caller[P, A]) (R, error) {
		invoke, err := ResolveCallerExtension(scoped, resolver)
		if err != nil {
			return zero, err
		}
		return invoke(ctx, wrap(scoped), arguments)
	})
}

// DispatchCallerOperation is RunCallerOperation for generated GraphQL
// dispatch, whose resolver caller and argument types are erased: run invokes
// resolver with the operation's caller.
func DispatchCallerOperation[P, A any](ctx context.Context, caller *Caller[P, A], resolver any, run func(context.Context, *Caller[P, A]) (any, error)) (any, error) {
	if run == nil {
		return nil, fmt.Errorf("P5_CUSTOM_OPERATION: resolver dispatch is required")
	}
	return runCallerOperation(ctx, caller, resolver, run)
}

// CallerOperationContext returns ctx carrying caller's actor, so code that reads
// the actor from the context sees this caller. A nil caller returns ctx
// unchanged. It is called by generated code; applications do not call it
// directly.
func CallerOperationContext[P, A any](ctx context.Context, caller *Caller[P, A]) context.Context {
	if caller == nil {
		return ctx
	}
	return golem.RuntimeContextWithActor(ctx, caller.actor)
}

func runCallerOperation[P, A, R any](ctx context.Context, caller *Caller[P, A], resolver any, run func(context.Context, *Caller[P, A]) (R, error)) (R, error) {
	var zero R
	if ctx == nil {
		return zero, fmt.Errorf("P5_CUSTOM_OPERATION: context is required")
	}
	if caller == nil || caller.app == nil || caller.policies == nil || caller.execution == 0 {
		return zero, fmt.Errorf("P5_CUSTOM_OPERATION: caller execution is unavailable")
	}
	operation, ok := caller.app.bindings.Operation(resolver)
	if !ok {
		return zero, fmt.Errorf("P5_CUSTOM_OPERATION: resolver is not a generated custom mutation")
	}
	ctx = CallerOperationContext(ctx, caller)
	ctx, observation := beginExecutionObservation(ctx, caller.app, caller.executor, golem.ModelID{}, observe.KindMutation, observe.OperationMutationCustom)
	var policies *policyruntime.Set
	var finishPolicy func()
	if caller.executor != nil && caller.executor.holdResolverGrants {
		if err := caller.executor.requireAdmitted(ctx); err != nil {
			finishObservation(observation, err)
			return zero, err
		}
		held, hide, release := caller.policies.WithinTransaction(operation)
		policies, finishPolicy = held, hide
		caller.executor.releaseAfterTransaction(release)
	} else {
		policies, finishPolicy = caller.policies.Within(operation)
	}
	scoped := *caller
	scoped.policies = policies
	finished := false
	defer func() {
		if !finished {
			finishPolicy()
			finishObservation(observation, errCustomOperationPanicked)
		}
	}()
	result, err := run(ctx, &scoped)
	finished = true
	finishPolicy()
	finishObservation(observation, err)
	return result, err
}
