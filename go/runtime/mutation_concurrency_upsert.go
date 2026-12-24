package runtime

import (
	"context"
	"errors"
	"fmt"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/concurrencyclaim"
	mutationbind "github.com/eleven-am/golem/go/internal/mutation/bind"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/eleven-am/golem/go/observe"
)

// CallerUpsertVersioned is CallerUpsert for a model with optimistic concurrency.
// expected states whether the target row must be absent or must exist at one
// exact version; with an existing-version expectation only the update branch
// can run. It is refused when the model does not declare optimistic
// concurrency or expected is invalid. Generated model clients call it.
func CallerUpsertVersioned[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ConcurrencyExpectation, create golem.CreateInput[M], update golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	return callerWrite(ctx, caller, operationConflict(descriptor.Metadata().ModelID(), "upsert", "mutation conflicted"), func(ctx context.Context, caller *Caller[P, A]) (golem.Row[M], error) {
		return callerUpsertVersioned(ctx, caller, descriptor, target, expected, create, update, projections...)
	})
}

func callerUpsertVersioned[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ConcurrencyExpectation, create golem.CreateInput[M], update golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	if caller == nil || caller.app == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeUnauthenticated, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	if err := requireVersionedModel(caller.app.registry, descriptor.Metadata().ModelID(), "upsert"); err != nil {
		return golem.Row[M]{}, err
	}
	expectation := concurrencyclaim.ConcurrencyExpectation(expected)
	if !concurrencyclaim.ValidExpectation(expectation) {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, descriptor.Metadata().ModelID(), fmt.Errorf("optimistic-concurrency upsert expectation is invalid"))
	}
	projection, err := prepareCallerScalarProjection(caller, descriptor, projections)
	if err != nil {
		return golem.Row[M]{}, err
	}
	frozenTarget, frozenCreate, frozenUpdate, err := freezeVersionedUpsertInputs(caller.app.registry, target, create, update, func(input golem.FrozenMutationInput) ([]golem.FieldID, error) {
		return callerCreatePreHookOwnedFields(caller.app, input)
	})
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, descriptor.Metadata().ModelID(), err)
	}
	if !concurrencyclaim.IsAbsent(expectation) {
		return executeCallerExistingVersionedUpsert(ctx, caller, descriptor, frozenTarget, frozenUpdate, existingExpectationConcurrencyClaim{expectation: expectation}, projection)
	}
	return executeCallerAbsentVersionedUpsert(ctx, caller, descriptor, frozenTarget, frozenCreate, frozenUpdate, projection)
}

// SystemUpsertVersioned is the unrestricted form of CallerUpsertVersioned.
func SystemUpsertVersioned[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ConcurrencyExpectation, create golem.CreateInput[M], update golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	ctx = withoutOperationLease(ctx)
	if callErr := system.executor.requireAdmitted(ctx); callErr != nil {
		return golem.Row[M]{}, callErr
	}
	if system.app == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "system execution is unavailable", nil)
	}
	if err := requireVersionedModel(system.app.registry, descriptor.Metadata().ModelID(), "upsert"); err != nil {
		return golem.Row[M]{}, err
	}
	expectation := concurrencyclaim.ConcurrencyExpectation(expected)
	if !concurrencyclaim.ValidExpectation(expectation) {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, descriptor.Metadata().ModelID(), fmt.Errorf("optimistic-concurrency upsert expectation is invalid"))
	}
	projection, err := prepareSystemScalarProjection(system, descriptor, projections)
	if err != nil {
		return golem.Row[M]{}, err
	}
	frozenTarget, frozenCreate, frozenUpdate, err := freezeVersionedUpsertInputs(system.app.registry, target, create, update, nil)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, descriptor.Metadata().ModelID(), err)
	}
	if !concurrencyclaim.IsAbsent(expectation) {
		return executeSystemExistingVersionedUpsert(ctx, system, descriptor, frozenTarget, frozenUpdate, existingExpectationConcurrencyClaim{expectation: expectation}, projection)
	}
	return executeSystemAbsentVersionedUpsert(ctx, system, descriptor, frozenTarget, frozenCreate, frozenUpdate, projection)
}

// CallerTxUpsertVersioned is CallerUpsertVersioned run on transaction.
func CallerTxUpsertVersioned[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ConcurrencyExpectation, create golem.CreateInput[M], update golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.caller == nil {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller transaction is unavailable", nil)
		}
		return CallerUpsertVersioned(ctx, transaction.caller, descriptor, target, expected, create, update, projections...)
	})
}

// SystemTxUpsertVersioned is SystemUpsertVersioned run on transaction.
func SystemTxUpsertVersioned[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ConcurrencyExpectation, create golem.CreateInput[M], update golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.system.app == nil {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "system transaction is unavailable", nil)
		}
		return SystemUpsertVersioned(ctx, transaction.system, descriptor, target, expected, create, update, projections...)
	})
}

func freezeVersionedUpsertInputs[M any](registry *schema.Registry, target golem.MutationTarget[M], create golem.CreateInput[M], update golem.UpdateInput[M], hookOwned func(golem.FrozenMutationInput) ([]golem.FieldID, error)) (golem.FrozenMutationTarget, golem.FrozenMutationInput, golem.FrozenMutationInput, error) {
	frozenTarget, err := golem.RuntimeFreezeMutationTarget(target)
	if err != nil {
		return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
	}
	frozenCreate, err := golem.RuntimeFreezeCreateInput(create)
	if err != nil {
		return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
	}
	frozenUpdate, err := golem.RuntimeFreezeUpdateInput(update)
	if err != nil {
		return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
	}
	if err := refuseVersionedNestedWrites(mutationir.Upsert, frozenCreate, frozenUpdate); err != nil {
		return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
	}
	var deferred []golem.FieldID
	if hookOwned != nil {
		deferred, err = hookOwned(frozenCreate)
		if err != nil {
			return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
		}
	}
	if _, _, err := mutationbind.CreateInputWithRuntimeOwnedFields(frozenCreate, registry, deferred); err != nil {
		return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
	}
	if _, err := mutationbind.UpdateInput(frozenUpdate, registry); err != nil {
		return golem.FrozenMutationTarget{}, golem.FrozenMutationInput{}, golem.FrozenMutationInput{}, err
	}
	return frozenTarget, frozenCreate, frozenUpdate, nil
}

func rebaseOptimisticUpsertError(model golem.ModelID, err error, faults providerfault.Classifier) error {
	if err == nil {
		return nil
	}
	var public *golem.Error
	if errors.As(err, &public) {
		return rebasePublicError(public, "upsert", model, public.Message, err)
	}
	return publicRootUpsertError(model, err, faults)
}

func executeObservedVersionedUpsertRetries[P, A, M any](ctx context.Context, app *App[P, A], source *executionBinding, model golem.ModelID, execute func(context.Context, uint32) (golem.Row[M], error)) (row golem.Row[M], resultErr error) {
	if app == nil || source == nil || execute == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", model, golem.FieldID{}, "mutation request is invalid", nil)
	}
	ctx, observation, deferred := beginDeferredExecutionObservation(ctx, app, source, model, observe.KindMutation, observe.OperationMutationUpsert)
	defer func() { finishDeferredObservation(observation, deferred, resultErr) }()
	maxAttempts := uint32(app.mutationLimits.upsertAttempts)
	if source.scoped {
		maxAttempts = 1
	}
	if maxAttempts == 0 {
		maxAttempts = 1
	}
	var last error
	for attempt := uint32(1); attempt <= maxAttempts; attempt++ {
		row, err := execute(ctx, attempt)
		if err == nil {
			return row, nil
		}
		last = err
		if mutationupsert.UniqueCollision(err, app.backend) {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeConflict, "upsert", model, golem.FieldID{}, "mutation conflicted", err)
		}
		if !mutationupsert.RetryableInterference(err, app.backend) {
			return golem.Row[M]{}, err
		}
	}
	return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeConflict, "upsert", model, golem.FieldID{}, "mutation conflicted", last)
}

func executeCallerExistingVersionedUpsert[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.FrozenMutationTarget, input golem.FrozenMutationInput, claim observedConcurrencyClaim, projection scalarMutationProjection) (golem.Row[M], error) {
	runtimeValues := newMutationRuntimeValues()
	program, hooks, afterPrecheck, err := prepareCallerVersionedScalarExecution(caller, descriptor, mutationir.Update, &input, target, projection, runtimeValues)
	if err != nil {
		return golem.Row[M]{}, rebaseOptimisticUpsertError(descriptor.Metadata().ModelID(), err, caller.app.backend)
	}
	return executeObservedVersionedUpsertRetries(ctx, caller.app, caller.executor, descriptor.Metadata().ModelID(), func(attemptContext context.Context, attempt uint32) (golem.Row[M], error) {
		row, executionErr := executeVersionedScalarKernel(attemptContext, caller.app, caller.executor, descriptor, projection, program, claim, hooks, afterPrecheck, attempt)
		return row, rebaseOptimisticUpsertError(descriptor.Metadata().ModelID(), executionErr, caller.app.backend)
	})
}

func executeSystemExistingVersionedUpsert[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], target golem.FrozenMutationTarget, input golem.FrozenMutationInput, claim observedConcurrencyClaim, projection scalarMutationProjection) (golem.Row[M], error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	requirements, err := projection.requirements(model)
	if err != nil {
		return golem.Row[M]{}, rebaseOptimisticUpsertError(descriptor.Metadata().ModelID(), publicMutationPreparationError(mutationir.Update, golem.ModelID(model), err), system.app.backend)
	}
	program, err := prepareSystemVersionedScalarProgram(system, scalarMutationPrepareRequest{operation: mutationir.Update, model: model, input: &input, target: &target, result: requirements, runtimeValues: newMutationRuntimeValues()})
	if err != nil {
		return golem.Row[M]{}, rebaseOptimisticUpsertError(descriptor.Metadata().ModelID(), publicMutationPreparationError(mutationir.Update, golem.ModelID(model), err), system.app.backend)
	}
	return executeObservedVersionedUpsertRetries(ctx, system.app, system.executor, descriptor.Metadata().ModelID(), func(attemptContext context.Context, attempt uint32) (golem.Row[M], error) {
		row, executionErr := executeVersionedScalarKernel(attemptContext, system.app, system.executor, descriptor, projection, program, claim, nil, func(context.Context, *sqlxUpsertAttempt) (mutationsql.Program, error) { return program, nil }, attempt)
		return row, rebaseOptimisticUpsertError(descriptor.Metadata().ModelID(), executionErr, system.app.backend)
	})
}
