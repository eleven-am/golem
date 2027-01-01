package runtime

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/observe"
)

// CallerTx is the opaque caller authorization and transaction capability used
// by generated transaction clients. Its fields deliberately expose neither
// the App database nor the underlying sqlx transaction.
type CallerTx[P, A any] struct {
	caller *Caller[P, A]
	scope  *usageGate
}

// SystemTx is the opaque unrestricted transaction capability used by
// generated system transaction clients.
type SystemTx[P, A any] struct {
	system    System[P, A]
	execution uint64
	scope     *usageGate
}

// undoOnPanic is the single owner of the runtime's panic contract for
// transaction-owning execution. A recovered panic performs exactly the site's
// own undo work and then re-raises the original value; a programmer panic is
// never converted into a public error. It must be deferred directly so that
// recover observes the panicking frame.
func undoOnPanic(undo func()) {
	if recovered := recover(); recovered != nil {
		undo()
		panic(recovered)
	}
}

// finishObservationOrPanic is the single owner of outcome finalization for the
// two public transaction entry points. A recovered panic closes the span as a
// panic failure and re-raises; an ordinary return closes it against err.
func finishObservationOrPanic(observation *observeexec.Span, observer *observeexec.DeferredObserver, err *error) {
	observer.Flush()
	if recovered := recover(); recovered != nil {
		observeexec.Finish(observation, observe.OutcomeFailure, observe.ReasonPanic)
		panic(recovered)
	}
	finishObservation(observation, *err)
}

// CallerTransaction owns the outer transaction around one generated caller
// callback.
func CallerTransaction[P, A any](ctx context.Context, caller *Caller[P, A], callback func(*CallerTx[P, A]) error, options ...golem.TransactionOption) error {
	if caller == nil || caller.app == nil || caller.policies == nil || caller.execution == 0 {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: caller execution is unavailable")
	}
	if caller.executor != nil && caller.executor.holdResolverGrants {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: adapter caller cannot open an independent transaction")
	}
	if ctx == nil || callback == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: context and callback are required")
	}
	isolation, attempts, err := golem.RuntimeTransactionOptionsWithDefault(options, mutationTransactionDefaultIsolation(caller.app.provider, caller.app.registry))
	if err != nil {
		return err
	}
	return retryConflicts(ctx, attempts, jitteredRetryBackoff, func() error { return callerTransactionAttempt(ctx, caller, callback, isolation) })
}

// JoinCallerMCPTransaction gives generated mutation callers scoped access to
// their admitted MCP transaction. An ordinary caller returns false without
// running callback. The callback neither owns the transaction nor retries it.
func JoinCallerMCPTransaction[P, A any](ctx context.Context, caller *Caller[P, A], callback func(context.Context, *CallerTx[P, A]) error) (bool, error) {
	if ctx == nil || callback == nil || caller == nil || caller.app == nil || caller.policies == nil || caller.execution == 0 {
		return false, fmt.Errorf("P4_RUNTIME_TRANSACTION: caller, context and callback are required")
	}
	binding := caller.executor
	if binding == nil || !binding.holdResolverGrants {
		return false, nil
	}
	if !binding.scoped {
		return true, errTransactionOperationNotAdmitted
	}
	if err := binding.requireAdmitted(ctx); err != nil {
		return true, err
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	ctx, finish, err := binding.beginCall(ctx)
	if err != nil {
		return true, err
	}
	defer finish()
	tx := &CallerTx[P, A]{caller: caller, scope: (&usageGate{}).init()}
	defer tx.scope.close()
	return true, callback(CallerOperationContext(ctx, caller), tx)
}

// WithCallerMutationTransaction runs one generated mutation adapter attempt.
// The supplied transaction, caller, and context are valid only in callback.
// Application code opens caller transactions through CallerTransaction.
func WithCallerMutationTransaction[P, A any](ctx context.Context, caller *Caller[P, A], callback func(context.Context, *CallerTx[P, A], *Caller[P, A]) error) error {
	if caller == nil || caller.app == nil || caller.policies == nil || caller.execution == 0 ||
		caller.executor == nil || caller.executor.scoped {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: standalone caller execution is unavailable")
	}
	if ctx == nil || callback == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: context and callback are required")
	}
	isolation := mutationTransactionDefaultIsolation(caller.app.provider, caller.app.registry)
	return callerTransactionAttemptWithContext(ctx, caller, func(ctx context.Context, tx *CallerTx[P, A]) error {
		ctx, finish, err := tx.caller.executor.beginCall(ctx)
		if err != nil {
			return err
		}
		defer finish()
		return callback(CallerOperationContext(ctx, tx.caller), tx, tx.caller)
	}, isolation, true)
}

func callerTransactionAttempt[P, A any](ctx context.Context, caller *Caller[P, A], callback func(*CallerTx[P, A]) error, isolation golem.IsolationLevel) error {
	return callerTransactionAttemptWithContext(ctx, caller, func(_ context.Context, tx *CallerTx[P, A]) error {
		return callback(tx)
	}, isolation, false)
}

func callerTransactionAttemptWithContext[P, A any](ctx context.Context, caller *Caller[P, A], callback func(context.Context, *CallerTx[P, A]) error, isolation golem.IsolationLevel, holdResolverGrants bool) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	plan, err := planMutationTransaction(caller.app.provider, caller.app.registry, isolation)
	if err != nil {
		return err
	}
	ctx, observation := beginObservation(ctx, caller.app, golem.ModelID{}, observe.KindTransaction, observe.OperationCallerTransaction)
	deferredObserver := observeexec.NewDeferredObserver(caller.app.observer)
	defer finishObservationOrPanic(observation, deferredObserver, &err)
	binding, err := beginAdmittedMutationTransaction(ctx, caller.app.database, plan, caller.app.mutationAdmission())
	if err != nil {
		return transactionBeginError("caller", err, caller.app.backend)
	}
	defer binding.releaseMutationWriter()
	transaction := binding.transaction
	binding.observation = observation
	binding.observer = deferredObserver
	binding.operationWrites = &operationWriteLog{}
	binding.holdResolverGrants = holdResolverGrants
	if err := binding.enableMutation(mutationConfig(caller.app, caller.executor)); err != nil {
		binding.close()
		return rollbackTransaction(transaction, err)
	}
	transactionCaller := &Caller[P, A]{
		app:       caller.app,
		policies:  caller.policies,
		actor:     caller.actor,
		execution: caller.execution,
		executor:  binding,
		auditID:   caller.auditID,
		principal: caller.principal,
	}
	capability := &CallerTx[P, A]{caller: transactionCaller}
	ctx = binding.writerLease.Context(ctx)
	return finishTransaction(ctx, transaction, binding, func() error { return callback(ctx, capability) })
}

// SystemTransaction owns the outer transaction around one generated system
// callback. It does not construct caller policy or make caller hooks available.
func SystemTransaction[P, A any](ctx context.Context, system System[P, A], callback func(*SystemTx[P, A]) error, options ...golem.TransactionOption) error {
	if system.app == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: system capability is unavailable")
	}
	if ctx == nil || callback == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: context and callback are required")
	}
	isolation, attempts, err := golem.RuntimeTransactionOptionsWithDefault(options, mutationTransactionDefaultIsolation(system.app.provider, system.app.registry))
	if err != nil {
		return err
	}
	return retryConflicts(ctx, attempts, jitteredRetryBackoff, func() error { return systemTransactionAttempt(ctx, system, callback, isolation) })
}

func systemTransactionAttempt[P, A any](ctx context.Context, system System[P, A], callback func(*SystemTx[P, A]) error, isolation golem.IsolationLevel) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	plan, err := planMutationTransaction(system.app.provider, system.app.registry, isolation)
	if err != nil {
		return err
	}
	ctx, observation := beginObservation(ctx, system.app, golem.ModelID{}, observe.KindTransaction, observe.OperationSystemTransaction)
	deferredObserver := observeexec.NewDeferredObserver(system.app.observer)
	defer finishObservationOrPanic(observation, deferredObserver, &err)
	binding, err := beginAdmittedMutationTransaction(ctx, system.app.database, plan, system.app.mutationAdmission())
	if err != nil {
		return transactionBeginError("system", err, system.app.backend)
	}
	defer binding.releaseMutationWriter()
	transaction := binding.transaction
	binding.observation = observation
	binding.observer = deferredObserver
	if err := binding.enableMutation(mutationConfig(system.app, system.executor)); err != nil {
		binding.close()
		return rollbackTransaction(transaction, err)
	}
	execution := system.app.nextExecution.Add(1)
	if execution == 0 {
		binding.close()
		return rollbackTransaction(transaction, fmt.Errorf("P6_RUNTIME_EXECUTION: execution identity exhausted"))
	}
	capability := &SystemTx[P, A]{system: System[P, A]{app: system.app, executor: binding}, execution: execution}
	return finishTransaction(ctx, transaction, binding, func() error { return callback(capability) })
}
