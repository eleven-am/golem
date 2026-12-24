package runtime

import (
	"context"
	"errors"
	"fmt"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationplan "github.com/eleven-am/golem/go/internal/mutation/plan"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/jmoiron/sqlx"
)

func executeCallerAbsentVersionedUpsert[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], target golem.FrozenMutationTarget, create, update golem.FrozenMutationInput, projection scalarMutationProjection) (golem.Row[M], error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	requirements, err := projection.requirements(model)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, golem.ModelID(model), err)
	}
	prepared, err := prepareCallerRootUpsert(caller, rootUpsertPrepareRequest{
		model: model, target: target, create: create, update: update, result: requirements,
		runtimeValues: newMutationRuntimeValues(), concurrencyAbsent: true, deferHookOwned: true,
	})
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, golem.ModelID(model), err)
	}
	hooks := &callerMutationHookExecution[A]{bindings: caller.app.bindings, actor: caller.actor, executor: func(binding *executionBinding, gate *hookExecutorGate) golem.HookExecutor {
		return newCallerHookExecutor(caller, binding, gate)
	}}
	return executeObservedVersionedUpsertRetries(ctx, caller.app, caller.executor, descriptor.Metadata().ModelID(), func(attemptContext context.Context, attempt uint32) (golem.Row[M], error) {
		return executeAbsentVersionedUpsertAttempt(attemptContext, caller.app, caller.executor, descriptor, projection, prepared, caller.policies, hooks, attempt)
	})
}

func executeSystemAbsentVersionedUpsert[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], target golem.FrozenMutationTarget, create, update golem.FrozenMutationInput, projection scalarMutationProjection) (golem.Row[M], error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	requirements, err := projection.requirements(model)
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, golem.ModelID(model), err)
	}
	prepared, err := prepareSystemRootUpsert(system, rootUpsertPrepareRequest{
		model: model, target: target, create: create, update: update, result: requirements,
		runtimeValues: newMutationRuntimeValues(), concurrencyAbsent: true,
	})
	if err != nil {
		return golem.Row[M]{}, publicMutationPreparationError(mutationir.Upsert, golem.ModelID(model), err)
	}
	return executeObservedVersionedUpsertRetries(ctx, system.app, system.executor, descriptor.Metadata().ModelID(), func(attemptContext context.Context, attempt uint32) (golem.Row[M], error) {
		return executeAbsentVersionedUpsertAttempt[P, A](attemptContext, system.app, system.executor, descriptor, projection, prepared, nil, nil, attempt)
	})
}

func executeAbsentVersionedUpsertAttempt[P, A, M any](ctx context.Context, app *App[P, A], source *executionBinding, descriptor golem.ModelDescriptor[M], projection scalarMutationProjection, prepared preparedRuntimeUpsert, policies mutationplan.PolicySet, hooks *callerMutationHookExecution[A], attemptOrdinal uint32) (row golem.Row[M], resultErr error) {
	backend := sqlxUpsertBackend{Classifier: app.backend, database: app.database, registry: app.registry, provider: app.provider, binding: source, mutation: mutationConfig(app, source)}
	if err := applyAbsentUpsertFault(ctx, absentUpsertFaultBegin, nil); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	generic, err := backend.Begin(ctx, prepared.kernel.TransactionRequirement(), attemptOrdinal)
	if err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	attempt, ok := generic.(*sqlxUpsertAttempt)
	if !ok || attempt == nil {
		return golem.Row[M]{}, publicRootUpsertError(descriptor.Metadata().ModelID(), fmt.Errorf("expect-absent upsert received a foreign transaction"), app.backend)
	}
	ctx = attempt.AdmitAttempt(ctx)
	committed := false
	defer func() {
		if !committed {
			if abortErr := attempt.Abort(); abortErr != nil {
				row = golem.Row[M]{}
				resultErr = golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "mutation could not be completed", errors.Join(resultErr, &concurrencyAbortFailure{cause: abortErr}))
			}
		}
	}()
	if err := applyAbsentUpsertFault(ctx, absentUpsertFaultGuard, attempt); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	if err := attempt.AcquireGuard(ctx, prepared.kernel.Guard()); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	if err := applyAbsentUpsertFault(ctx, absentUpsertFaultAuthorizedProbe, attempt); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	rows, err := attempt.Probe(ctx, prepared.kernel.ProbeStatement())
	if err != nil || rows > 1 {
		if err == nil {
			err = fmt.Errorf("expect-absent authorized probe returned %d rows", rows)
		}
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	if rows == 1 {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeConflict, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "mutation conflicted", nil)
	}
	if err := applyAbsentUpsertFault(ctx, absentUpsertFaultExactProbe, attempt); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	rows, err = attempt.Probe(ctx, prepared.kernel.ExactSelectorProbeStatement())
	if err != nil || rows > 1 {
		if err == nil {
			err = fmt.Errorf("expect-absent private selector probe returned %d rows", rows)
		}
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	if rows == 1 {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeNotFound, "upsert", descriptor.Metadata().ModelID(), golem.FieldID{}, "record not found", nil)
	}
	executor := runtimeUpsertBranchExecutor[P, A, M]{app: app, descriptor: descriptor, projection: projection, prepared: prepared, binding: source, policies: policies, hooks: hooks}
	if err := applyAbsentUpsertFault(ctx, absentUpsertFaultBeforeCreate, attempt); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	value, err := executeAbsentCreateSavepoint(ctx, attempt, func() (any, error) {
		return executor.ExecuteBranch(ctx, attempt, prepared.kernel.CreateBranch(), mutationupsert.NewFrozenValues(nil))
	})
	if err != nil {
		if mutationupsert.UniqueCollision(err, app.backend) {
			return reclassifyAbsentCollision[M](ctx, attempt, prepared.kernel, descriptor.Metadata().ModelID())
		}
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	if cleanup, present := prepared.kernel.CleanupStatement(); present {
		if err := applyAbsentUpsertFault(ctx, absentUpsertFaultCleanup, attempt); err != nil {
			return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
		}
		rows, err = attempt.Query(ctx, cleanup)
		if err != nil || rows != 1 {
			if err == nil {
				err = fmt.Errorf("expect-absent selector guard cleanup returned %d rows", rows)
			}
			return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
		}
	}
	if err := applyAbsentUpsertFault(ctx, absentUpsertFaultFinish, attempt); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	if err := attempt.Finish(ctx); err != nil {
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(descriptor.Metadata().ModelID(), err, app.backend)
	}
	committed = true
	row, ok = value.(golem.Row[M])
	if !ok {
		return golem.Row[M]{}, publicRootUpsertError(descriptor.Metadata().ModelID(), fmt.Errorf("expect-absent create branch returned an invalid result"), app.backend)
	}
	return row, nil
}

func executeAbsentCreateSavepoint(ctx context.Context, attempt *sqlxUpsertAttempt, execute func() (any, error)) (any, error) {
	if attempt == nil || attempt.binding == nil || execute == nil {
		return nil, fmt.Errorf("expect-absent create savepoint is unavailable")
	}
	execer, ok := attempt.queryer.(sqlx.ExecerContext)
	if !ok {
		return nil, fmt.Errorf("expect-absent create queryer cannot own a savepoint")
	}
	state, err := attempt.binding.mutationState()
	if err != nil {
		return nil, err
	}
	scope, err := state.beginScope(ctx)
	if err != nil {
		return nil, err
	}
	const savepoint = `"golem_oc_absent_create"`
	if _, err := execer.ExecContext(ctx, "SAVEPOINT "+savepoint); err != nil {
		_ = scope.rollback()
		return nil, err
	}
	value, executionErr := execute()
	if executionErr != nil {
		cleanupErr := execMutationCleanup(ctx, execer, "ROLLBACK TO SAVEPOINT "+savepoint, "RELEASE SAVEPOINT "+savepoint)
		scopeErr := scope.rollback()
		if cleanupErr != nil || scopeErr != nil {
			return nil, &absentCreateRollbackFailure{cause: errors.Join(executionErr, cleanupErr, scopeErr)}
		}
		return nil, executionErr
	}
	if _, err := execer.ExecContext(ctx, "RELEASE SAVEPOINT "+savepoint); err != nil {
		_ = scope.rollback()
		return nil, err
	}
	if err := scope.release(); err != nil {
		return nil, err
	}
	return value, nil
}

func reclassifyAbsentCollision[M any](ctx context.Context, attempt *sqlxUpsertAttempt, program mutationupsert.Program, model golem.ModelID) (golem.Row[M], error) {
	rows, err := attempt.Probe(ctx, program.ProbeStatement())
	if err != nil || rows > 1 {
		if err == nil {
			err = fmt.Errorf("expect-absent collision reach probe returned %d rows", rows)
		}
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(model, err, attempt.binding.mutation.faults)
	}
	if rows == 1 {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeConflict, "upsert", model, golem.FieldID{}, "mutation conflicted", nil)
	}
	rows, err = attempt.Probe(ctx, program.ExactSelectorProbeStatement())
	if err != nil || rows > 1 {
		if err == nil {
			err = fmt.Errorf("expect-absent collision private probe returned %d rows", rows)
		}
		return golem.Row[M]{}, publicAbsentUpsertExecutionError(model, err, attempt.binding.mutation.faults)
	}
	if rows == 1 {
		return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeNotFound, "upsert", model, golem.FieldID{}, "record not found", nil)
	}
	return golem.Row[M]{}, golem.RuntimeOperationError(golem.CodeConflict, "upsert", model, golem.FieldID{}, "mutation conflicted", nil)
}

func publicAbsentUpsertExecutionError(model golem.ModelID, err error, faults providerfault.Classifier) error {
	if limited, ok := publicLimitError("upsert", model, err); ok {
		return limited
	}
	var cleanup *absentCreateRollbackFailure
	if errors.As(err, &cleanup) {
		return golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", model, golem.FieldID{}, "mutation could not be completed", err)
	}
	if mutationupsert.RetryableInterference(err, faults) {
		return golem.RuntimeOperationError(golem.CodeConflict, "upsert", model, golem.FieldID{}, "mutation conflicted", err)
	}
	var hook *mutationHookFailure
	if errors.As(err, &hook) {
		return golem.RuntimeOperationError(golem.CodeBadUserInput, "upsert", model, golem.FieldID{}, "mutation hook rejected the operation", err)
	}
	return publicRootUpsertError(model, err, faults)
}

type absentUpsertFaultStage uint8

const (
	absentUpsertFaultBegin absentUpsertFaultStage = iota + 1
	absentUpsertFaultGuard
	absentUpsertFaultAuthorizedProbe
	absentUpsertFaultExactProbe
	absentUpsertFaultBeforeCreate
	absentUpsertFaultCleanup
	absentUpsertFaultFinish
)

type absentUpsertFault func(absentUpsertFaultStage, *sqlxUpsertAttempt) error
type absentUpsertFaultContextKey struct{}

type absentCreateRollbackFailure struct{ cause error }

func (failure *absentCreateRollbackFailure) Error() string {
	return "expect-absent create savepoint rollback failed"
}
func (failure *absentCreateRollbackFailure) Unwrap() error { return failure.cause }
func (*absentCreateRollbackFailure) UntrustedRetryCause()  {}

// contextWithAbsentUpsertFault is an unexported deterministic provider-fault
// seam used only by runtime acceptance tests. Production contexts never carry
// this key; the mutation protocol remains otherwise unchanged.
func contextWithAbsentUpsertFault(ctx context.Context, fault absentUpsertFault) context.Context {
	if ctx == nil || fault == nil {
		return ctx
	}
	return context.WithValue(ctx, absentUpsertFaultContextKey{}, fault)
}

func applyAbsentUpsertFault(ctx context.Context, stage absentUpsertFaultStage, attempt *sqlxUpsertAttempt) error {
	if ctx == nil {
		return nil
	}
	fault, _ := ctx.Value(absentUpsertFaultContextKey{}).(absentUpsertFault)
	if fault == nil {
		return nil
	}
	return fault(stage, attempt)
}
