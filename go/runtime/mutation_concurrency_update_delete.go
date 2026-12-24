package runtime

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/observe"
)

// CallerUpdateVersioned is the typed generated-client ABI for one caller CAS.
func CallerUpdateVersioned[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, input golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	return callerWrite(ctx, caller, operationConflict(descriptor.Metadata().ModelID(), "update", "mutation conflicted"), func(ctx context.Context, caller *Caller[P, A]) (golem.Row[M], error) {
		return callerUpdateVersioned(ctx, caller, descriptor, target, expected, input, projections...)
	})
}

func callerUpdateVersioned[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, input golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	if caller == nil || caller.app == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeUnauthenticated, "update", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	if err := requireVersionedModel(caller.app.registry, descriptor.Metadata().ModelID(), "update"); err != nil {
		return golem.Row[M]{}, err
	}
	claim, err := freezeScalarConcurrencyClaim(expected)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Update, descriptor.Metadata().ModelID(), err)
	}
	projection, err := prepareCallerScalarProjection(caller, descriptor, projections)
	if err != nil {
		return golem.Row[M]{}, err
	}
	frozenInput, err := golem.RuntimeFreezeUpdateInput(input)
	if err != nil {
		return golem.Row[M]{}, err
	}
	if err := refuseVersionedNestedWrites(mutationir.Update, frozenInput); err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Update, descriptor.Metadata().ModelID(), err)
	}
	frozenTarget, err := golem.RuntimeFreezeMutationTarget(target)
	if err != nil {
		return golem.Row[M]{}, err
	}
	return executeCallerVersionedRootScalar(ctx, caller, descriptor, mutationir.Update, &frozenInput, frozenTarget, claim, projection, mutationir.Update)
}

// CallerDeleteVersioned is the typed generated-client ABI for one caller CAS.
func CallerDeleteVersioned[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, projections ...golem.Projection[M]) (golem.Row[M], error) {
	return callerWrite(ctx, caller, operationConflict(descriptor.Metadata().ModelID(), "delete", "mutation conflicted"), func(ctx context.Context, caller *Caller[P, A]) (golem.Row[M], error) {
		return callerDeleteVersioned(ctx, caller, descriptor, target, expected, projections...)
	})
}

func callerDeleteVersioned[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, projections ...golem.Projection[M]) (golem.Row[M], error) {
	if caller == nil || caller.app == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeUnauthenticated, "delete", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	if err := requireVersionedModel(caller.app.registry, descriptor.Metadata().ModelID(), "delete"); err != nil {
		return golem.Row[M]{}, err
	}
	claim, err := freezeScalarConcurrencyClaim(expected)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Delete, descriptor.Metadata().ModelID(), err)
	}
	projection, err := prepareCallerScalarProjection(caller, descriptor, projections)
	if err != nil {
		return golem.Row[M]{}, err
	}
	frozenTarget, err := golem.RuntimeFreezeMutationTarget(target)
	if err != nil {
		return golem.Row[M]{}, err
	}
	return executeCallerVersionedRootScalar(ctx, caller, descriptor, mutationir.Delete, nil, frozenTarget, claim, projection, mutationir.Delete)
}

// SystemUpdateVersioned is the unrestricted form of CallerUpdateVersioned.
func SystemUpdateVersioned[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, input golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	ctx = withoutOperationLease(ctx)
	if callErr := system.executor.requireAdmitted(ctx); callErr != nil {
		return golem.Row[M]{}, callErr
	}
	if system.app == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "update", descriptor.Metadata().ModelID(), golem.FieldID{}, "system execution is unavailable", nil)
	}
	if err := requireVersionedModel(system.app.registry, descriptor.Metadata().ModelID(), "update"); err != nil {
		return golem.Row[M]{}, err
	}
	claim, err := freezeScalarConcurrencyClaim(expected)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Update, descriptor.Metadata().ModelID(), err)
	}
	projection, err := prepareSystemScalarProjection(system, descriptor, projections)
	if err != nil {
		return golem.Row[M]{}, err
	}
	frozenInput, err := golem.RuntimeFreezeUpdateInput(input)
	if err != nil {
		return golem.Row[M]{}, err
	}
	if err := refuseVersionedNestedWrites(mutationir.Update, frozenInput); err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Update, descriptor.Metadata().ModelID(), err)
	}
	frozenTarget, err := golem.RuntimeFreezeMutationTarget(target)
	if err != nil {
		return golem.Row[M]{}, err
	}
	return executeSystemVersionedRootScalar(ctx, system, descriptor, mutationir.Update, &frozenInput, frozenTarget, claim, projection, mutationir.Update)
}

// SystemDeleteVersioned is the unrestricted form of CallerDeleteVersioned.
func SystemDeleteVersioned[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, projections ...golem.Projection[M]) (golem.Row[M], error) {
	ctx = withoutOperationLease(ctx)
	if callErr := system.executor.requireAdmitted(ctx); callErr != nil {
		return golem.Row[M]{}, callErr
	}
	if system.app == nil {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "delete", descriptor.Metadata().ModelID(), golem.FieldID{}, "system execution is unavailable", nil)
	}
	if err := requireVersionedModel(system.app.registry, descriptor.Metadata().ModelID(), "delete"); err != nil {
		return golem.Row[M]{}, err
	}
	claim, err := freezeScalarConcurrencyClaim(expected)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Delete, descriptor.Metadata().ModelID(), err)
	}
	projection, err := prepareSystemScalarProjection(system, descriptor, projections)
	if err != nil {
		return golem.Row[M]{}, err
	}
	frozenTarget, err := golem.RuntimeFreezeMutationTarget(target)
	if err != nil {
		return golem.Row[M]{}, err
	}
	return executeSystemVersionedRootScalar(ctx, system, descriptor, mutationir.Delete, nil, frozenTarget, claim, projection, mutationir.Delete)
}

func executeSystemVersionedRootScalar[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], operation mutationir.Operation, input *golem.FrozenMutationInput, target golem.FrozenMutationTarget, claim observedConcurrencyClaim, projection scalarMutationProjection, observedOperation mutationir.Operation) (result golem.Row[M], resultErr error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	ctx, observation, deferred := beginDeferredExecutionObservation(ctx, system.app, system.executor, golem.ModelID(model), observe.KindMutation, mutationObservationOperation(observedOperation))
	defer func() { finishDeferredObservation(observation, deferred, resultErr) }()
	requirements, err := projection.requirements(model)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(operation, golem.ModelID(model), err)
	}
	program, err := prepareSystemVersionedScalarProgram(system, scalarMutationPrepareRequest{operation: operation, model: model, input: input, target: &target, result: requirements, runtimeValues: newMutationRuntimeValues()})
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(operation, golem.ModelID(model), err)
	}
	return executeVersionedScalarKernel(ctx, system.app, system.executor, descriptor, projection, program, claim, nil, func(context.Context, *sqlxUpsertAttempt) (mutationsql.Program, error) { return program, nil }, 1)
}

// CallerTxUpdateVersioned is CallerUpdateVersioned run on transaction.
func CallerTxUpdateVersioned[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, input golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.caller == nil {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "update", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller transaction is unavailable", nil)
		}
		return CallerUpdateVersioned(ctx, transaction.caller, descriptor, target, expected, input, projections...)
	})
}

// CallerTxDeleteVersioned is CallerDeleteVersioned run on transaction.
func CallerTxDeleteVersioned[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, projections ...golem.Projection[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.caller == nil {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "delete", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller transaction is unavailable", nil)
		}
		return CallerDeleteVersioned(ctx, transaction.caller, descriptor, target, expected, projections...)
	})
}

// SystemTxUpdateVersioned is SystemUpdateVersioned run on transaction.
func SystemTxUpdateVersioned[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, input golem.UpdateInput[M], projections ...golem.Projection[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.system.app == nil {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "update", descriptor.Metadata().ModelID(), golem.FieldID{}, "system transaction is unavailable", nil)
		}
		return SystemUpdateVersioned(ctx, transaction.system, descriptor, target, expected, input, projections...)
	})
}

// SystemTxDeleteVersioned is SystemDeleteVersioned run on transaction.
func SystemTxDeleteVersioned[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], target golem.MutationTarget[M], expected golem.ExistingVersion, projections ...golem.Projection[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.system.app == nil {
			return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeBadUserInput, "delete", descriptor.Metadata().ModelID(), golem.FieldID{}, "system transaction is unavailable", nil)
		}
		return SystemDeleteVersioned(ctx, transaction.system, descriptor, target, expected, projections...)
	})
}
