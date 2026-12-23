package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	"github.com/eleven-am/golem/go/internal/mutation/rowlock"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	"github.com/eleven-am/golem/go/internal/observeexec"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/eleven-am/golem/go/observe"
	"github.com/jmoiron/sqlx"
)

// executionBinding is the single SQL execution authority carried by a prepared
// operation. A binding is tied to the App database that created it, so a
// transaction-bound operation can never silently fall back to another App or
// to the App's connection pool.
type executionBinding struct {
	database            *sqlx.DB
	executor            sqlx.QueryerContext
	transaction         *sqlx.Tx
	historySerializable bool
	active              atomic.Bool
	scoped              bool
	nextScope           atomic.Uint64
	invalidation        atomic.Uint64
	stateMu             sync.Mutex
	state               *mutationState
	stateErr            error
	mutation            executionMutationConfig
	observation         *observeexec.Span
	observer            observe.Observer
	commitMu            sync.Mutex
	commitActions       []func()
	operationWrites     *operationWriteLog
	serving             atomic.Bool
	calls               usageGate
	locks               *rowlock.Ledger
	releaseMu           sync.Mutex
	releases            []func()
}

func (binding *executionBinding) releaseAfterTransaction(release func()) {
	binding.releaseMu.Lock()
	defer binding.releaseMu.Unlock()
	binding.releases = append(binding.releases, release)
}

func (binding *executionBinding) releaseOperations() {
	binding.releaseMu.Lock()
	releases := binding.releases
	binding.releases = nil
	binding.releaseMu.Unlock()
	for _, release := range releases {
		release()
	}
}

func (binding *executionBinding) afterCommit(action func()) {
	if binding != nil && action != nil {
		binding.commitMu.Lock()
		binding.commitActions = append(binding.commitActions, action)
		binding.commitMu.Unlock()
	}
}

func (binding *executionBinding) notifyQueue() {
	if binding == nil {
		return
	}
	binding.commitMu.Lock()
	actions := binding.commitActions
	binding.commitActions = nil
	binding.commitMu.Unlock()
	for _, action := range actions {
		action()
	}
}

type executionMutationConfig struct {
	dependencyEvidence bool
	dependencyWriter   [16]byte
	faults             providerfault.Classifier
	enabled            bool
	provider           policyir.Provider
	registry           *schema.Registry
	eventSchemas       *eventSchemaHistory
	limits             normalizedMutationLimits
	afterCommitError   func(context.Context, golem.AfterCommitFailure)
	invalidate         func()
	eventObserver      events.Observer
	outboxNamespace    string
	queueWake          func()
	eventWake          func()
	// flushSemantic writes the transaction's semantic marks and schedules their
	// drain on the same executor the outbox rows use. It is nil only for an
	// execution that owns no application.
	flushSemantic func(context.Context, sqlx.ExecerContext, []semanticMark) error
}

func databaseExecution(database *sqlx.DB) *executionBinding {
	binding := &executionBinding{database: database, executor: database}
	binding.active.Store(true)
	return binding
}

func transactionExecution(database *sqlx.DB, transaction *sqlx.Tx) *executionBinding {
	binding := &executionBinding{database: database, executor: transaction, transaction: transaction, scoped: true, locks: rowlock.NewLedger()}
	binding.active.Store(true)
	return binding
}

func scopedExecution(database *sqlx.DB, executor sqlx.QueryerContext) *executionBinding {
	binding := &executionBinding{database: database, executor: executor, scoped: true, locks: rowlock.NewLedger()}
	binding.active.Store(true)
	return binding
}

func (binding *executionBinding) rowLocks() *rowlock.Ledger {
	if binding == nil {
		return nil
	}
	return binding.locks
}

func (binding *executionBinding) lockSession(queryer sqlx.QueryerContext, registry *schema.Registry, provider policyir.Provider, maxParameters int) rowlock.Session {
	return rowlock.Session{Ledger: binding.rowLocks(), Queryer: queryer, Registry: registry, Provider: provider, MaxParameters: uint32(maxParameters)}
}

func (binding *executionBinding) queryerFor(database *sqlx.DB) (sqlx.QueryerContext, error) {
	if binding == nil || database == nil || binding.database != database || binding.executor == nil {
		return nil, fmt.Errorf("P4_RUNTIME_EXECUTOR: execution binding does not belong to this application")
	}
	if !binding.active.Load() {
		return nil, fmt.Errorf("P4_RUNTIME_EXECUTOR: transaction execution has ended")
	}
	return observingQueryer{inner: binding.executor, transaction: binding.observation}, nil
}

type observingQueryer struct {
	inner       sqlx.QueryerContext
	transaction *observeexec.Span
}

func (observingQueryer) GolemRecordsStatements() {}

func (queryer observingQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	observeexec.RecordStatement(ctx, queryer.transaction)
	return queryer.inner.QueryContext(ctx, query, args...)
}

func (queryer observingQueryer) QueryxContext(ctx context.Context, query string, args ...any) (*sqlx.Rows, error) {
	observeexec.RecordStatement(ctx, queryer.transaction)
	return queryer.inner.QueryxContext(ctx, query, args...)
}

func (queryer observingQueryer) QueryRowxContext(ctx context.Context, query string, args ...any) *sqlx.Row {
	observeexec.RecordStatement(ctx, queryer.transaction)
	return queryer.inner.QueryRowxContext(ctx, query, args...)
}

func (queryer observingQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	observeexec.RecordStatement(ctx, queryer.transaction)
	execer, ok := queryer.inner.(sqlx.ExecerContext)
	if !ok {
		return nil, fmt.Errorf("P8_OBSERVE_EXECUTOR: query executor cannot execute statements")
	}
	return execer.ExecContext(ctx, query, args...)
}

func recordQueryerStatement(ctx context.Context, queryer sqlx.QueryerContext, additional ...*observeexec.Span) {
	if _, alreadyObserved := queryer.(observingQueryer); !alreadyObserved {
		observeexec.RecordStatement(ctx, additional...)
	}
}

// transactionFor is the future mutation-kernel seam. Runtime mutation entry
// points must request this transaction rather than accepting an arbitrary SQL
// executor or reaching back to App.database.
func (binding *executionBinding) transactionFor(database *sqlx.DB) (*sqlx.Tx, error) {
	if _, err := binding.queryerFor(database); err != nil {
		return nil, err
	}
	if binding.transaction == nil {
		return nil, fmt.Errorf("P4_RUNTIME_EXECUTOR: operation requires a transaction-bound executor")
	}
	return binding.transaction, nil
}

func (binding *executionBinding) close() {
	if binding != nil && binding.scoped {
		binding.active.Store(false)
	}
}

func (binding *executionBinding) nextSavepoint() (uint64, error) {
	if binding == nil || binding.transaction == nil || !binding.active.Load() {
		return 0, fmt.Errorf("P4_RUNTIME_EXECUTOR: active transaction is required for savepoint")
	}
	value := binding.nextScope.Add(1)
	if value == 0 {
		return 0, fmt.Errorf("P4_RUNTIME_EXECUTOR: savepoint identity exhausted")
	}
	return value, nil
}

// invalidationEpoch is the execution-wide cache generation. P3 currently
// retains no cross-operation loader or decision cache; future caches must
// snapshot this value and clear or rebuild when it changes.
func (binding *executionBinding) invalidationEpoch() uint64 {
	if binding == nil {
		return 0
	}
	return binding.invalidation.Load()
}

func (binding *executionBinding) invalidateExecution() {
	if binding != nil {
		binding.invalidation.Add(1)
	}
}

func (binding *executionBinding) enableMutation(config executionMutationConfig) error {
	if binding == nil || !config.enabled {
		return fmt.Errorf("P4_MUTATION_STATE: execution mutation configuration is unavailable")
	}
	binding.stateMu.Lock()
	defer binding.stateMu.Unlock()
	if binding.state != nil || binding.stateErr != nil {
		return binding.stateErr
	}
	binding.mutation = config
	binding.state, binding.stateErr = newMutationState(config.limits, [16]byte{})
	if binding.stateErr == nil {
		binding.state.binding = binding
		binding.state.observer = config.eventObserver
	}
	if binding.stateErr == nil && config.invalidate != nil {
		binding.stateErr = binding.state.setInvalidation(config.invalidate)
	}
	return binding.stateErr
}

func (binding *executionBinding) mutationState() (*mutationState, error) {
	if binding == nil {
		return nil, fmt.Errorf("P4_MUTATION_STATE: execution binding is unavailable")
	}
	binding.stateMu.Lock()
	defer binding.stateMu.Unlock()
	if binding.stateErr != nil {
		return nil, binding.stateErr
	}
	if binding.state == nil {
		return nil, fmt.Errorf("P4_MUTATION_STATE: execution has no outer mutation state")
	}
	return binding.state, nil
}

func (binding *executionBinding) discardMutation() {
	if binding == nil {
		return
	}
	binding.stateMu.Lock()
	state := binding.state
	binding.stateMu.Unlock()
	state.discarded()
}

func mutationConfig[P, A any](app *App[P, A], execution *executionBinding) executionMutationConfig {
	if app == nil {
		return executionMutationConfig{}
	}
	publicProvider := golem.SQLite
	if app.provider == policyir.ProviderPostgreSQL {
		publicProvider = golem.PostgreSQL
	}
	namespace, _ := app.registry.PhysicalSystemNamespace(publicProvider)
	return executionMutationConfig{
		dependencyEvidence: app.eventDependencyEvidence, dependencyWriter: app.dependencyWriter,
		faults: app.backend, enabled: true, provider: app.provider, limits: app.mutationLimits,
		registry: app.registry, eventSchemas: app.eventSchemas,
		afterCommitError: app.afterCommitError, invalidate: execution.invalidateExecution,
		outboxNamespace: string(namespace), flushSemantic: app.flushSemanticMarks,
		queueWake: app.queueWorker.Wake, eventWake: app.wakeEventPublisher, eventObserver: app.eventObserver,
	}
}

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
	if ctx == nil || callback == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: context and callback are required")
	}
	isolation, attempts, err := golem.RuntimeTransactionOptionsWithDefault(options, mutationTransactionDefaultIsolation(caller.app.provider, caller.app.registry))
	if err != nil {
		return err
	}
	return retryConflicts(ctx, attempts, jitteredRetryBackoff, func() error { return callerTransactionAttempt(ctx, caller, callback, isolation) })
}

func callerTransactionAttempt[P, A any](ctx context.Context, caller *Caller[P, A], callback func(*CallerTx[P, A]) error, isolation golem.IsolationLevel) (err error) {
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
	binding, err := beginMutationTransaction(ctx, caller.app.database, plan)
	if err != nil {
		return transactionBeginError("caller", err, caller.app.backend)
	}
	transaction := binding.transaction
	binding.observation = observation
	binding.observer = deferredObserver
	binding.operationWrites = &operationWriteLog{}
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
	}
	capability := &CallerTx[P, A]{caller: transactionCaller}
	return finishTransaction(ctx, transaction, binding, func() error { return callback(capability) })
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
	binding, err := beginMutationTransaction(ctx, system.app.database, plan)
	if err != nil {
		return transactionBeginError("system", err, system.app.backend)
	}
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

func transactionBeginOptions(provider policyir.Provider, isolation golem.IsolationLevel) *sql.TxOptions {
	if provider == policyir.ProviderPostgreSQL && isolation == golem.Serializable {
		return &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	return nil
}

func transactionBeginError(scope string, err error, faults providerfault.Classifier) error {
	if providerInterference(err, faults) {
		return transactionConflict("begin "+scope+" transaction conflicted with another transaction", err)
	}
	return fmt.Errorf("P4_RUNTIME_TRANSACTION: begin %s transaction: %w", scope, err)
}

const (
	retryBackoffBase = 5 * time.Millisecond
	retryBackoffCap  = 200 * time.Millisecond
)

func retryConflicts(ctx context.Context, attempts int, backoff func(int) time.Duration, attempt func() error) error {
	err := attempt()
	for retry := 1; retry < attempts && isConflict(err); retry++ {
		timer := time.NewTimer(backoff(retry))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		err = attempt()
	}
	return err
}

func jitteredRetryBackoff(retry int) time.Duration {
	ceiling := retryBackoffCap
	if retry < 7 {
		ceiling = min(retryBackoffBase<<(retry-1), retryBackoffCap)
	}
	return time.Duration(rand.Int64N(int64(ceiling) + 1))
}

func isConflict(err error) bool {
	var failure *golem.Error
	return errors.As(err, &failure) && failure.Code == golem.CodeConflict
}

func providerInterference(err error, faults providerfault.Classifier) bool {
	var failure *golem.Error
	return !errors.As(err, &failure) && mutationupsert.ClassifyProviderFault(err, faults) == providerfault.Interference
}

func transactionConflict(message string, cause error) error {
	return golem.RuntimeOperationError(golem.CodeConflict, "transaction", golem.ModelID{}, golem.FieldID{}, message, cause)
}

// CallerTxSystem is the policy escape: it returns the unrestricted system
// stance for the caller transaction's own transaction, execution binding and
// execution identity, so a write it performs commits or rolls back with every
// caller write in the same transaction. Nothing it does is policy-checked.
// Every call emits a transaction.system_escape observation so a deployment can
// count how often application code leaves the authorized path. It returns nil
// for a transaction that never owned a caller execution.
func CallerTxSystem[P, A any](transaction *CallerTx[P, A]) *SystemTx[P, A] {
	if transaction == nil || transaction.caller == nil || transaction.caller.app == nil || transaction.caller.execution == 0 {
		return nil
	}
	caller := transaction.caller
	if transaction.scope == nil || !transaction.scope.isClosed() {
		observeSystemEscape(caller.app, caller.executor)
	}
	return &SystemTx[P, A]{system: System[P, A]{app: caller.app, executor: caller.executor}, execution: caller.execution, scope: transaction.scope}
}

func observeSystemEscape[P, A any](app *App[P, A], execution *executionBinding) {
	_, observation := beginExecutionObservationPhase(context.Background(), app, execution, golem.ModelID{}, observe.KindTransaction, observe.OperationSystemEscape, observe.PhaseOpen)
	finishObservation(observation, nil)
}

func finishTransaction(ctx context.Context, transaction *sqlx.Tx, binding *executionBinding, callback func() error) (err error) {
	defer binding.close()
	defer binding.releaseOperations()
	defer undoOnPanic(func() {
		binding.discardMutation()
		_ = transaction.Rollback()
	})

	callbackErr := func() error {
		defer binding.closeCalls()
		return callback()
	}()
	if callbackErr != nil {
		binding.discardMutation()
		return rollbackTransaction(transaction, callbackErr)
	}
	if contextErr := ctx.Err(); contextErr != nil {
		binding.discardMutation()
		return rollbackTransaction(transaction, contextErr)
	}
	if err := flushMutationBinding(ctx, transaction, binding); err != nil {
		binding.discardMutation()
		if providerInterference(err, binding.mutation.faults) {
			err = transactionConflict("transaction flush conflicted with another transaction", err)
		}
		return rollbackTransaction(transaction, err)
	}
	if commitErr := binding.operationWrites.commit(reportUnknownCommit(ctx, transaction.Commit, binding.mutation.faults)); commitErr != nil {
		binding.discardMutation()
		if errors.Is(commitErr, policyruntime.ErrOperationEnded) {
			_ = transaction.Rollback()
			return binding.operationWrites.refusal()
		}
		if providerInterference(commitErr, binding.mutation.faults) {
			return transactionConflict("transaction commit conflicted with another transaction", commitErr)
		}
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: commit: %w", commitErr)
	}
	commitMutationBinding(ctx, binding)
	return nil
}

func flushMutationBinding(ctx context.Context, executor sqlx.ExecerContext, binding *executionBinding) error {
	state, err := binding.mutationState()
	if err != nil {
		return err
	}
	switch mutationHistoryWriterVersion {
	case mutationfact.FormatVersion:
		// The reader release continues ordinary V3 automatic writing.
	case mutationfact.HistoryFactVersion:
		if err := finalizeMutationHistory(ctx, binding); err != nil {
			return err
		}
	default:
		return fmt.Errorf("P5_POLICY_HISTORY: automatic writer format is unsupported")
	}
	if err := state.flush(ctx, executor, binding.mutation); err != nil {
		return err
	}
	if state.hasSemanticMarks() {
		binding.afterCommit(binding.mutation.queueWake)
	}
	if state.hasFacts() {
		binding.afterCommit(binding.mutation.eventWake)
	}
	return nil
}

func commitMutationBinding(ctx context.Context, binding *executionBinding) {
	state, err := binding.mutationState()
	if err != nil {
		return
	}
	state.committed(ctx, binding.mutation.afterCommitError)
	binding.notifyQueue()
}

func rollbackTransaction(transaction *sqlx.Tx, cause error) error {
	if rollbackErr := transaction.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
		return errors.Join(cause, fmt.Errorf("P4_RUNTIME_TRANSACTION: rollback: %w", rollbackErr))
	}
	return cause
}

// sqliteImmediateConnection is the small ownership surface shared by the
// standalone SQLite mutation boundaries. Once COMMIT succeeds, a later driver
// Close error cannot truthfully be reported as a failed mutation: the database
// change is already durable and retrying it could duplicate the write.
type sqliteImmediateConnection interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Close() error
}

func commitSQLiteImmediate(ctx context.Context, connection sqliteImmediateConnection, committed func(), faults providerfault.Classifier) error {
	if connection == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: SQLite connection is unavailable")
	}
	if err := commitWithinOperation(ctx, func() error {
		_, err := connection.ExecContext(ctx, "COMMIT")
		return err
	}, faults); err != nil {
		return err
	}
	if committed != nil {
		committed()
	}
	// COMMIT is the operation's durable success boundary. Close is cleanup and
	// must not turn that success into an ordinary retryable operation error.
	_ = connection.Close()
	return nil
}

// CallerTxFindMany is the transaction-bound equivalent of CallerFindMany.
// Generated Tx model clients call this seam; it preserves caller hooks and
// policy isolation while forcing every statement through the bound sqlx.Tx.
func CallerTxFindMany[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) ([]golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) ([]golem.Row[M], error) {
		if transaction == nil || transaction.caller == nil {
			return nil, fmt.Errorf("P4_RUNTIME_TRANSACTION: caller transaction is unavailable")
		}
		return CallerFindMany(ctx, transaction.caller, descriptor, options...)
	})
}

// CallerTxFindFirst is CallerFindFirst run on transaction.
func CallerTxFindFirst[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (golem.Row[M], bool, error) {
	return foundRow(transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (foundRowResult[M], error) {
		if transaction == nil || transaction.caller == nil {
			return foundRowResult[M]{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: caller transaction is unavailable")
		}
		row, present, err := CallerFindFirst(ctx, transaction.caller, descriptor, options...)
		return foundRowResult[M]{row: row, found: present}, err
	}))
}

// CallerTxFindUnique is CallerFindUnique run on transaction.
func CallerTxFindUnique[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.caller == nil {
			return golem.Row[M]{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: caller transaction is unavailable")
		}
		return CallerFindUnique(ctx, transaction.caller, descriptor, selector, options...)
	})
}

// CallerTxCount is CallerCount run on transaction.
func CallerTxCount[P, A, M any](ctx context.Context, transaction *CallerTx[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (int64, error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (int64, error) {
		if transaction == nil || transaction.caller == nil {
			return 0, fmt.Errorf("P4_RUNTIME_TRANSACTION: caller transaction is unavailable")
		}
		return CallerCount(ctx, transaction.caller, descriptor, options...)
	})
}

// SystemTxFindMany is SystemFindMany run on transaction.
func SystemTxFindMany[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) ([]golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) ([]golem.Row[M], error) {
		if transaction == nil || transaction.system.app == nil {
			return nil, fmt.Errorf("P4_RUNTIME_TRANSACTION: system transaction is unavailable")
		}
		return SystemFindMany(ctx, transaction.system, descriptor, options...)
	})
}

// SystemTxFindFirst is SystemFindFirst run on transaction.
func SystemTxFindFirst[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (golem.Row[M], bool, error) {
	return foundRow(transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (foundRowResult[M], error) {
		if transaction == nil || transaction.system.app == nil {
			return foundRowResult[M]{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: system transaction is unavailable")
		}
		row, present, err := SystemFindFirst(ctx, transaction.system, descriptor, options...)
		return foundRowResult[M]{row: row, found: present}, err
	}))
}

// SystemTxFindUnique is SystemFindUnique run on transaction.
func SystemTxFindUnique[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (golem.Row[M], error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (golem.Row[M], error) {
		if transaction == nil || transaction.system.app == nil {
			return golem.Row[M]{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: system transaction is unavailable")
		}
		return SystemFindUnique(ctx, transaction.system, descriptor, selector, options...)
	})
}

// SystemTxCount is SystemCount run on transaction.
func SystemTxCount[P, A, M any](ctx context.Context, transaction *SystemTx[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (int64, error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (int64, error) {
		if transaction == nil || transaction.system.app == nil {
			return 0, fmt.Errorf("P4_RUNTIME_TRANSACTION: system transaction is unavailable")
		}
		return SystemCount(ctx, transaction.system, descriptor, options...)
	})
}

func readFaultCode(err error, faults providerfault.Classifier) golem.ErrorCode {
	if providerInterference(err, faults) {
		return golem.CodeConflict
	}
	return golem.CodeBadUserInput
}
