package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	"github.com/eleven-am/golem/go/internal/observeexec"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/observe"
)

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

func prepareCallerVersionedScalarExecution[P, A, M any](caller *Caller[P, A], descriptor golem.ModelDescriptor[M], operation mutationir.Operation, input *golem.FrozenMutationInput, target golem.FrozenMutationTarget, projection scalarMutationProjection, runtimeValues *mutationRuntimeValues) (mutationsql.Program, *callerMutationHookExecution[A], func(context.Context, *sqlxUpsertAttempt) (mutationsql.Program, error), error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	requirements, err := projection.requirements(model)
	if err != nil {
		return mutationsql.Program{}, nil, nil, publicMutationPreparationError(operation, golem.ModelID(model), err)
	}
	if runtimeValues == nil {
		runtimeValues = newMutationRuntimeValues()
	}
	request := scalarMutationPrepareRequest{operation: operation, model: model, input: input, target: &target, result: requirements, runtimeValues: runtimeValues}
	program, err := prepareCallerVersionedScalarProgram(caller, request)
	if err != nil {
		return mutationsql.Program{}, nil, nil, publicMutationPreparationError(operation, golem.ModelID(model), err)
	}
	hooks := &callerMutationHookExecution[A]{bindings: caller.app.bindings, actor: caller.actor, executor: func(binding *executionBinding, gate *hookExecutorGate) golem.HookExecutor {
		return newCallerHookExecutor(caller, binding, gate)
	}}
	afterPrecheck := func(kernelContext context.Context, _ *sqlxUpsertAttempt) (mutationsql.Program, error) {
		hookRequest, hookErr := scalarBeforeHookRequest(operation, golem.ModelID(model), input, &target)
		if hookErr != nil {
			return mutationsql.Program{}, hookErr
		}
		prepared := program
		validate := func(transformed golem.RuntimeMutationHookRequest) error {
			transformedInput, transformedTarget, partsErr := scalarRequestParts(transformed)
			if partsErr != nil {
				return partsErr
			}
			if transformedTarget == nil || !equalFrozenMutationTarget(target, *transformedTarget) {
				return fmt.Errorf("optimistic-concurrency before hook changed the immutable target")
			}
			if transformedInput != nil {
				if refusal := refuseVersionedNestedWrites(operation, *transformedInput); refusal != nil {
					return refusal
				}
			}
			next, prepareErr := prepareCallerVersionedScalarProgram(caller, scalarMutationPrepareRequest{operation: operation, model: model, input: transformedInput, target: transformedTarget, result: requirements, runtimeValues: runtimeValues, hookAuthored: hookAuthoredSystemFields(caller.app.registry, input, transformedInput)})
			if prepareErr == nil {
				prepared = next
			}
			return prepareErr
		}
		hookContext := golem.RuntimeContextWithActor(kernelContext, caller.actor)
		hookContext, hookObservation := observeexec.BeginChild(hookContext, golem.ModelID(model), observe.KindHook, hookObservationOperation(hookRequest.Operation()), observe.PhaseBefore)
		transformed, hookErr := invokeMutationBeforeHooks(hookContext, caller.app.bindings, hookRequest, validate)
		finishObservation(hookObservation, hookErr)
		if hookErr != nil {
			return mutationsql.Program{}, &mutationHookFailure{operation: hookRequest.Operation(), phase: golem.HookBefore, cause: hookErr}
		}
		if hookErr = validate(transformed); hookErr != nil {
			return mutationsql.Program{}, &mutationHookFailure{operation: hookRequest.Operation(), phase: golem.HookBefore, cause: hookErr}
		}
		return prepared, nil
	}
	return program, hooks, afterPrecheck, nil
}

func executeCallerVersionedRootScalar[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], operation mutationir.Operation, input *golem.FrozenMutationInput, target golem.FrozenMutationTarget, claim observedConcurrencyClaim, projection scalarMutationProjection, observedOperation mutationir.Operation) (result golem.Row[M], resultErr error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	ctx, observation, deferred := beginDeferredExecutionObservation(ctx, caller.app, caller.executor, golem.ModelID(model), observe.KindMutation, mutationObservationOperation(observedOperation))
	defer func() { finishDeferredObservation(observation, deferred, resultErr) }()
	program, hooks, prepareAfterPrecheck, err := prepareCallerVersionedScalarExecution(caller, descriptor, operation, input, target, projection, newMutationRuntimeValues())
	if err != nil {
		return golem.Row[M]{}, err
	}
	return executeVersionedScalarKernel(ctx, caller.app, caller.executor, descriptor, projection, program, claim, hooks, prepareAfterPrecheck, 1)
}

func executeVersionedScalarKernel[P, A, M any](ctx context.Context, app *App[P, A], source *executionBinding, descriptor golem.ModelDescriptor[M], projection scalarMutationProjection, initial mutationsql.Program, claim observedConcurrencyClaim, hooks *callerMutationHookExecution[A], afterPrecheck func(context.Context, *sqlxUpsertAttempt) (mutationsql.Program, error), attemptOrdinal uint32) (row golem.Row[M], resultErr error) {
	backend := sqlxUpsertBackend{Classifier: app.backend, database: app.database, registry: app.registry, provider: app.provider, binding: source, mutation: mutationConfig(app, source)}
	generic, err := backend.Begin(ctx, initial.TransactionRequirement(), attemptOrdinal)
	if err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(initial.Operation(), scalarMutationProviderFailureKind(err, app.backend), 0, 0, "concurrency transaction could not begin", err))
	}
	attempt, ok := generic.(*sqlxUpsertAttempt)
	if !ok || attempt == nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(initial.Operation(), scalarMutationInvariant, 0, 0, "concurrency transaction is invalid", nil))
	}
	ctx = attempt.AdmitAttempt(ctx)
	committed := false
	defer func() {
		if !committed {
			if abortErr := attempt.Abort(); abortErr != nil {
				row = golem.Row[M]{}
				resultErr = golem.RuntimeOperationError(golem.CodeBadUserInput, scalarMutationOperationName(initial.Operation()), descriptor.Metadata().ModelID(), golem.FieldID{}, "mutation could not be completed", errors.Join(resultErr, &concurrencyAbortFailure{cause: abortErr}))
			}
		}
	}()
	statements := initial.Statements()
	if len(statements) < 2 || statements[0].Role() != mutationsql.SelectPreImage || !initial.RequiresConcurrencyPrecheck() {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(initial.Operation(), scalarMutationInvariant, 0, 0, "concurrency program has no exact pre-image boundary", nil))
	}
	arguments, err := scalarMutationArguments(initial.Operation(), 0, statements[0], nil)
	if err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), err)
	}
	preimage, err := queryMutationStatement(ctx, attempt.queryer, attempt.binding, app.registry, policyir.ModelID(descriptor.Metadata().ModelID()), app.provider, initial.Operation(), 0, statements[0], arguments)
	if err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), err)
	}
	field, enabled := initial.OptimisticConcurrency()
	if !enabled {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(initial.Operation(), scalarMutationInvariant, 0, 0, "concurrency field is absent from program", nil))
	}
	if err := claim.validateObserved(preimage, field, initial.Operation()); err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), err)
	}
	program, err := afterPrecheck(ctx, attempt)
	if err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), err)
	}
	nextStatements := program.Statements()
	if nextField, ok := program.OptimisticConcurrency(); !program.RequiresConcurrencyPrecheck() || !ok || nextField != field || len(nextStatements) < 2 {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "concurrency program changed after precheck", nil))
	}
	if !sameConcurrencyPrecheck(statements[0], nextStatements[0]) {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(program.Operation(), scalarMutationInvalid, mutationsql.SelectPreImage, 0, "before hook changed the locked precheck contract", nil))
	}
	row, err = executeVersionedScalarProjectionOnAttempt(ctx, app, attempt, descriptor, projection, program, preimage, hooks)
	if err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), err)
	}
	if err := attempt.Finish(ctx); err != nil {
		return golem.Row[M]{}, publicScalarMutationError(descriptor.Metadata().ModelID(), scalarMutationError(program.Operation(), scalarMutationProviderFailureKind(err, app.backend), 0, 0, "concurrency transaction could not commit", err))
	}
	committed = true
	return row, nil
}

func sameConcurrencyPrecheck(left, right mutationsql.Statement) bool {
	if left.Role() != mutationsql.SelectPreImage || right.Role() != mutationsql.SelectPreImage || left.SQL() != right.SQL() || left.Cardinality() != right.Cardinality() {
		return false
	}
	leftColumns, rightColumns := left.Columns(), right.Columns()
	if len(leftColumns) != len(rightColumns) {
		return false
	}
	for index := range leftColumns {
		if leftColumns[index].FieldID() != rightColumns[index].FieldID() || leftColumns[index].Alias() != rightColumns[index].Alias() {
			return false
		}
	}
	leftAuthorizations, rightAuthorizations := left.AuthorizationColumns(), right.AuthorizationColumns()
	if len(leftAuthorizations) != len(rightAuthorizations) {
		return false
	}
	for index := range leftAuthorizations {
		if leftAuthorizations[index].FieldID() != rightAuthorizations[index].FieldID() || leftAuthorizations[index].Alias() != rightAuthorizations[index].Alias() {
			return false
		}
	}
	leftBindings, rightBindings := left.Bindings(), right.Bindings()
	if len(leftBindings) != len(rightBindings) {
		return false
	}
	for index := range leftBindings {
		leftValue, leftStatic := leftBindings[index].StaticValue()
		rightValue, rightStatic := rightBindings[index].StaticValue()
		if !leftStatic || !rightStatic || !equalMutationPhysicalValue(leftValue, rightValue) {
			return false
		}
	}
	return true
}

func executeVersionedScalarProjectionOnAttempt[P, A, M any](ctx context.Context, app *App[P, A], attempt *sqlxUpsertAttempt, descriptor golem.ModelDescriptor[M], projection scalarMutationProjection, program mutationsql.Program, preimage scalarMutationStatementResult, hooks *callerMutationHookExecution[A]) (golem.Row[M], error) {
	model := policyir.ModelID(descriptor.Metadata().ModelID())
	var verified scalarMutationVerifiedObserver
	if hooks != nil {
		verified = hooks.verifiedObserver(app.registry)
	}
	if !projection.active {
		if _, err := executeVersionedScalarProgramAfterPrecheck(ctx, attempt.queryer, attempt.binding, app.registry, model, app.provider, program, preimage, nil, verified); err != nil {
			return golem.Row[M]{}, err
		}
		return golem.RuntimeReadRow(descriptor)
	}
	var projected golem.Row[M]
	materialized := false
	identity := program.IdentityVerification()
	imageStatement := identity.AfterStatement()
	observeAt := uint32(len(program.Statements()) - 1)
	if program.Operation() == mutationir.Delete {
		var present bool
		imageStatement, present = identity.BeforeStatement()
		if !present {
			return golem.Row[M]{}, scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "delete projection has no locked pre-image", nil)
		}
		observeAt = imageStatement
	}
	observer := func(observerContext context.Context, observerBinding *executionBinding, statement uint32, execution scalarMutationExecution) error {
		if statement != observeAt {
			return nil
		}
		source, ok := execution.statement(imageStatement)
		if !ok {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, statement, "versioned mutation result image is absent", nil)
		}
		value, err := materializeScalarMutationProjection(observerContext, app, observerBinding, descriptor, projection.planned, source)
		if err != nil {
			return err
		}
		projected, materialized = value, true
		return nil
	}
	if _, err := executeVersionedScalarProgramAfterPrecheck(ctx, attempt.queryer, attempt.binding, app.registry, model, app.provider, program, preimage, observer, verified); err != nil {
		return golem.Row[M]{}, err
	}
	if !materialized {
		return golem.Row[M]{}, scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "versioned mutation projection was not materialized", nil)
	}
	return projected, nil
}
