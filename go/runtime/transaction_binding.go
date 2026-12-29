package runtime

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/mutation/rowlock"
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
	holdResolverGrants  bool
	serving             atomic.Bool
	calls               usageGate
	locks               *rowlock.Ledger
	releaseMu           sync.Mutex
	releases            []func()
	releaseWriter       func()
	writerLease         *providerhandle.MutationWriterLease
}

func (binding *executionBinding) releaseMutationWriter() {
	if release := binding.releaseWriter; release != nil {
		binding.releaseWriter = nil
		release()
	}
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
	writerAdmission    providerhandle.MutationWriterAdmission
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
		faults: app.backend, writerAdmission: app.writerAdmission, enabled: true, provider: app.provider, limits: app.mutationLimits,
		registry: app.registry, eventSchemas: app.eventSchemas,
		afterCommitError: app.afterCommitError, invalidate: execution.invalidateExecution,
		outboxNamespace: string(namespace), flushSemantic: app.flushSemanticMarks,
		queueWake: app.queueWorker.Wake, eventWake: app.wakeEventPublisher, eventObserver: app.eventObserver,
	}
}
