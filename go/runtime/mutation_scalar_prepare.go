package runtime

import (
	"github.com/eleven-am/golem/go/golem"
	mutationbind "github.com/eleven-am/golem/go/internal/mutation/bind"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationplan "github.com/eleven-am/golem/go/internal/mutation/plan"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

type scalarMutationPrepareRequest struct {
	operation         mutationir.Operation
	model             policyir.ModelID
	input             *golem.FrozenMutationInput
	target            *golem.FrozenMutationTarget
	result            mutationir.ImageRequirements
	forceHookSnapshot bool
	runtimeValues     *mutationRuntimeValues
	hookAuthored      []golem.FieldID
}

// prepareCallerScalarProgram is the single pre-transaction caller path for
// root scalar Create, Update, and Delete. Binding, selector/read
// classification, policy resolution, plan construction, and SQL rendering all
// finish before any execution can begin or join a transaction.
func prepareCallerScalarProgram[P, A any](caller *Caller[P, A], request scalarMutationPrepareRequest) (mutationsql.Program, error) {
	if caller == nil || caller.app == nil || caller.policies == nil {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "caller mutation preparation is unavailable", nil)
	}
	return prepareScalarProgram(request, mutationir.Caller, caller.app, caller.policies, false)
}

func prepareCallerVersionedScalarProgram[P, A any](caller *Caller[P, A], request scalarMutationPrepareRequest) (mutationsql.Program, error) {
	if caller == nil || caller.app == nil || caller.policies == nil {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "caller versioned mutation preparation is unavailable", nil)
	}
	return prepareScalarProgram(request, mutationir.Caller, caller.app, caller.policies, true)
}

// prepareSystemScalarProgram uses the same binder, planner, and renderer but
// supplies the explicit System stance. The planner therefore cannot acquire a
// caller policy or accidentally invoke Go authorization evaluation.
func prepareSystemScalarProgram[P, A any](system System[P, A], request scalarMutationPrepareRequest) (mutationsql.Program, error) {
	if system.app == nil {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "system mutation preparation is unavailable", nil)
	}
	return prepareScalarProgram(request, mutationir.System, system.app, nil, false)
}

func prepareSystemVersionedScalarProgram[P, A any](system System[P, A], request scalarMutationPrepareRequest) (mutationsql.Program, error) {
	if system.app == nil {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "system versioned mutation preparation is unavailable", nil)
	}
	return prepareScalarProgram(request, mutationir.System, system.app, nil, true)
}

func prepareScalarProgram[P, A any](request scalarMutationPrepareRequest, stance mutationir.Stance, app *App[P, A], policies mutationplan.PolicySet, versioned bool) (mutationsql.Program, error) {
	if app == nil || request.model == (policyir.ModelID{}) || request.result.ModelID() != request.model {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "mutation model or result requirements are invalid", nil)
	}
	if request.operation != mutationir.Create && request.operation != mutationir.Update && request.operation != mutationir.Delete {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "preparation accepts only root scalar create, update, and delete", nil)
	}
	bounds, err := mutationir.NewStatementBounds(uint32(app.mutationLimits.statementParameters), uint32(app.mutationLimits.touchedRows))
	if err != nil {
		return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvariant, 0, 0, "runtime mutation limits could not form statement bounds", err)
	}
	planning := mutationplan.RootRequest{
		DependencyEvidence: app.eventDependencyEvidence,
		Stance:             stance, Operation: request.operation, Model: request.model,
		Registry: app.registry, Policies: policies, Result: request.result,
		Retry: mutationir.NoRetry, Bounds: bounds, ReadRelationDepth: app.readLimits.plan.MaxRelationDepth,
	}
	planning.ConcurrencyPrecheck = versioned && stance == mutationir.Caller && request.operation == mutationir.Update
	if stance == mutationir.Caller {
		planning.Hooks = mutationHookInventory(app.bindings, golem.ModelID(request.model))
		if request.forceHookSnapshot {
			switch request.operation {
			case mutationir.Create:
				planning.Hooks.Create = append(planning.Hooks.Create, mutationir.TransactionAfterHook)
			case mutationir.Update:
				planning.Hooks.Update = append(planning.Hooks.Update, mutationir.TransactionAfterHook)
			case mutationir.Delete:
				planning.Hooks.Delete = append(planning.Hooks.Delete, mutationir.TransactionAfterHook)
			}
		}
	}
	switch request.operation {
	case mutationir.Create:
		if request.input == nil || request.target != nil {
			return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "create requires input and forbids a target", nil)
		}
		bound, _, bindErr := mutationbind.CreateInputFromHook(*request.input, app.registry, nil, request.hookAuthored)
		if bindErr != nil {
			return mutationsql.Program{}, bindErr
		}
		values := request.runtimeValues
		if values == nil {
			values = newMutationRuntimeValues()
		}
		bound, bindErr = values.apply(bound, app.registry)
		if bindErr != nil {
			return mutationsql.Program{}, bindErr
		}
		planning.Create = &bound
	case mutationir.Update:
		if request.input == nil || request.target == nil {
			return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "update requires input and target", nil)
		}
		boundInput, bindErr := mutationbind.UpdateInputFromHook(*request.input, app.registry, request.hookAuthored)
		if bindErr != nil {
			return mutationsql.Program{}, bindErr
		}
		values := request.runtimeValues
		if values == nil {
			values = newMutationRuntimeValues()
		}
		boundInput, bindErr = values.apply(boundInput, app.registry)
		if bindErr != nil {
			return mutationsql.Program{}, bindErr
		}
		boundTarget, bindErr := mutationbind.Target(*request.target, golem.ModelID(request.model), app.registry)
		if bindErr != nil {
			return mutationsql.Program{}, bindErr
		}
		planning.Update, planning.Target = &boundInput, &boundTarget
	case mutationir.Delete:
		if request.input != nil || request.target == nil {
			return mutationsql.Program{}, scalarMutationError(request.operation, scalarMutationInvalid, 0, 0, "delete requires a target and forbids input", nil)
		}
		boundTarget, bindErr := mutationbind.Target(*request.target, golem.ModelID(request.model), app.registry)
		if bindErr != nil {
			return mutationsql.Program{}, bindErr
		}
		planning.Target = &boundTarget
	}
	planned, err := mutationplan.BuildRoot(planning)
	if err != nil {
		return mutationsql.Program{}, err
	}
	var program mutationsql.Program
	if versioned {
		program, err = mutationsql.RenderVersioned(planned, app.registry, app.provider, app.capabilities)
	} else {
		program, err = mutationsql.Render(planned, app.registry, app.provider, app.capabilities)
	}
	if err != nil {
		return mutationsql.Program{}, err
	}
	return program, nil
}
