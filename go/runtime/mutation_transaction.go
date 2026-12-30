package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/jmoiron/sqlx"
)

// mutationTransactionPlan is resolved before an outer transaction begins.
// Savepoints reuse their outer binding and cannot upgrade its certificate.
// Options are owned values so no caller can change a plan through a pointer.
type mutationTransactionPlan struct {
	options      sql.TxOptions
	hasOptions   bool
	serializable bool
	valid        bool
}

func mutationTransactionDefaultIsolation(provider policyir.Provider, registry *schema.Registry) golem.IsolationLevel {
	if provider == policyir.ProviderPostgreSQL && mutationHistoryWriterRequired(registry) {
		return golem.Serializable
	}
	return golem.ReadCommitted
}

func planMutationTransaction(provider policyir.Provider, registry *schema.Registry, isolation golem.IsolationLevel) (mutationTransactionPlan, error) {
	return resolveMutationTransactionPlan(provider, isolation, mutationHistoryWriterRequired(registry))
}

// resolveMutationTransactionPlan has no retry or writer side effects. A
// required history transaction must be rejected here rather than downgraded
// after application code has read or written through the transaction.
func resolveMutationTransactionPlan(provider policyir.Provider, isolation golem.IsolationLevel, historyRequired bool) (mutationTransactionPlan, error) {
	if provider != policyir.ProviderPostgreSQL && provider != policyir.ProviderSQLite {
		return mutationTransactionPlan{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: transaction provider is unsupported")
	}
	if isolation != golem.ReadCommitted && isolation != golem.Serializable {
		return mutationTransactionPlan{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: transaction isolation is unsupported")
	}
	if provider == policyir.ProviderPostgreSQL && historyRequired && isolation != golem.Serializable {
		return mutationTransactionPlan{}, fmt.Errorf("P5_POLICY_HISTORY: PostgreSQL historical writing requires Serializable transaction isolation")
	}
	plan := mutationTransactionPlan{valid: true}
	if options := transactionBeginOptions(provider, isolation); options != nil {
		plan.options, plan.hasOptions = *options, true
		plan.serializable = provider == policyir.ProviderPostgreSQL && options.Isolation == sql.LevelSerializable
	}
	return plan, nil
}

type mutationTransactionAdmission struct {
	sqlite           providerhandle.MutationWriterAdmission
	sqliteGeneration func(context.Context, sqlx.QueryerContext) error
	postgresql       func(context.Context, *sql.TxOptions) (*sqlx.Tx, func(), error)
}

func (app *App[P, A]) mutationAdmission() mutationTransactionAdmission {
	return mutationTransactionAdmission{
		sqlite: app.writerAdmission, sqliteGeneration: app.semantic.SQLiteWriteGeneration(), postgresql: app.semantic.PostgreSQLWriter(),
	}
}

func (admission mutationTransactionAdmission) checkSQLite(ctx context.Context, executor sqlx.QueryerContext) error {
	if admission.sqliteGeneration == nil {
		return nil
	}
	return admission.sqliteGeneration(ctx, executor)
}

// beginAdmittedMutationTransaction admits a writer before opening the outer
// transaction. Calls using an existing transaction bypass begin.
func beginAdmittedMutationTransaction(ctx context.Context, database *sqlx.DB, plan mutationTransactionPlan, admission mutationTransactionAdmission) (*executionBinding, error) {
	if ctx == nil || database == nil || !plan.valid {
		return nil, fmt.Errorf("P4_RUNTIME_TRANSACTION: context, database, and resolved transaction plan are required")
	}
	if admission.postgresql != nil {
		return beginReviewedPostgreSQLMutation(ctx, database, plan, admission.postgresql)
	}
	if admission.sqlite == nil && admission.sqliteGeneration == nil {
		return beginMutationTransaction(ctx, database, plan)
	}
	lease, release, err := providerhandle.AcquireScopedMutationWriter(ctx, database, admission.sqlite)
	if err != nil {
		return nil, err
	}
	connection, err := database.Connx(ctx)
	if err != nil {
		release()
		return nil, err
	}
	binding, err := beginMutationTransactionOn(ctx, database, plan, connection.BeginTxx)
	if err != nil {
		_ = connection.Close()
		release()
		return nil, err
	}
	binding.writerLease = lease
	binding.releaseWriter = func() {
		// Close waits for the connection's transaction to finish, including
		// a rollback started by database/sql because the context ended.
		_ = connection.Close()
		release()
	}
	if err := admission.checkSQLite(ctx, binding.transaction); err != nil {
		_ = binding.transaction.Rollback()
		binding.releaseMutationWriter()
		return nil, err
	}
	return binding, nil
}

func beginReviewedPostgreSQLMutation(ctx context.Context, database *sqlx.DB, plan mutationTransactionPlan, begin func(context.Context, *sql.TxOptions) (*sqlx.Tx, func(), error)) (*executionBinding, error) {
	var release func()
	binding, err := beginMutationTransactionOn(ctx, database, plan, func(ctx context.Context, options *sql.TxOptions) (*sqlx.Tx, error) {
		transaction, cleanup, err := begin(ctx, options)
		release = cleanup
		return transaction, err
	})
	if err != nil {
		return nil, err
	}
	binding.releaseWriter = release
	return binding, nil
}

func beginAdmittedSQLiteImmediate(ctx context.Context, database *sqlx.DB, admission mutationTransactionAdmission) (*sqliteImmediateMutation, error) {
	lease, release, err := providerhandle.AcquireScopedMutationWriter(ctx, database, admission.sqlite)
	if err != nil {
		return nil, err
	}
	connection, err := database.Connx(ctx)
	if err != nil {
		release()
		return nil, err
	}
	if _, err := connection.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		_ = connection.Close()
		release()
		return nil, err
	}
	binding := scopedExecution(database, connection)
	binding.writerLease = lease
	immediate := &sqliteImmediateMutation{connection: connection, binding: binding, releaseWriter: release}
	if err := admission.checkSQLite(ctx, connection); err != nil {
		return nil, errors.Join(err, immediate.rollback(ctx))
	}
	return immediate, nil
}

// beginMutationTransaction is the only issuer of a PostgreSQL history
// snapshot certificate. The binding is created only after the driver accepts
// the resolved isolation. Retry and commit ownership stay with each caller.
func beginMutationTransaction(ctx context.Context, database *sqlx.DB, plan mutationTransactionPlan) (*executionBinding, error) {
	if database == nil {
		return nil, fmt.Errorf("P4_RUNTIME_TRANSACTION: context, database, and resolved transaction plan are required")
	}
	return beginMutationTransactionOn(ctx, database, plan, database.BeginTxx)
}

func beginMutationTransactionOn(ctx context.Context, database *sqlx.DB, plan mutationTransactionPlan, begin func(context.Context, *sql.TxOptions) (*sqlx.Tx, error)) (*executionBinding, error) {
	if ctx == nil || database == nil || !plan.valid {
		return nil, fmt.Errorf("P4_RUNTIME_TRANSACTION: context, database, and resolved transaction plan are required")
	}
	var options *sql.TxOptions
	if plan.hasOptions {
		copy := plan.options
		options = &copy
	}
	transaction, err := begin(ctx, options)
	if err != nil {
		return nil, err
	}
	binding := transactionExecution(database, transaction)
	binding.historySerializable = plan.serializable
	return binding, nil
}
