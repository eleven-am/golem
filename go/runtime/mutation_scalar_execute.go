package runtime

import (
	"context"
	"errors"

	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/jmoiron/sqlx"
)

func executeSystemScalarProgram[P, A any](ctx context.Context, system System[P, A], model policyir.ModelID, program mutationsql.Program) (scalarMutationExecution, error) {
	if system.app == nil || system.executor == nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "system mutation execution is unavailable", nil)
	}
	return executeScalarMutationProgramConfigured(ctx, system.app.database, system.app.provider, system.app.registry, model, system.executor, program, mutationConfig(system.app, system.executor), nil)
}

func executeScalarMutationProgramConfigured(ctx context.Context, database *sqlx.DB, provider policyir.Provider, registry *schema.Registry, model policyir.ModelID, binding *executionBinding, program mutationsql.Program, config executionMutationConfig, observer scalarMutationStatementObserver) (result scalarMutationExecution, err error) {
	return executeScalarMutationProgramWithObservers(ctx, database, provider, registry, model, binding, program, config, observer, nil)
}

func executeScalarMutationProgramWithObservers(ctx context.Context, database *sqlx.DB, provider policyir.Provider, registry *schema.Registry, model policyir.ModelID, binding *executionBinding, program mutationsql.Program, config executionMutationConfig, observer scalarMutationStatementObserver, verified scalarMutationVerifiedObserver) (result scalarMutationExecution, err error) {
	if ctx == nil || database == nil || registry == nil || model == (policyir.ModelID{}) || binding == nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "context, database, registry, model, and execution binding are required", nil)
	}
	if contextErr := ctx.Err(); contextErr != nil {
		return scalarMutationExecution{}, contextErr
	}
	if err := validateScalarProgramProvider(provider, program); err != nil {
		return scalarMutationExecution{}, err
	}
	if _, err := binding.queryerFor(database); err != nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "execution binding is unavailable", err)
	}

	if binding.transaction != nil {
		transaction, transactionErr := binding.transactionFor(database)
		if transactionErr != nil {
			return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "bound transaction is unavailable", transactionErr)
		}
		return executeScalarProgramOnTransactionObserved(ctx, transaction, binding, registry, model, provider, program, observer, verified)
	}
	if binding.scoped {
		queryer, queryErr := binding.queryerFor(database)
		if queryErr != nil {
			return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "scoped transaction executor is unavailable", queryErr)
		}
		return executeScalarProgramOnQueryerObserved(ctx, queryer, binding, registry, model, provider, program, observer, verified)
	}

	plan, planErr := planMutationTransaction(provider, registry, mutationTransactionDefaultIsolation(provider, registry))
	if planErr != nil {
		return scalarMutationExecution{}, planErr
	}
	transactionBinding, beginErr := beginAdmittedMutationTransaction(ctx, database, plan, config.writerAdmission)
	if beginErr != nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationProviderFailureKind(beginErr, config.faults), 0, 0, "transaction could not begin", beginErr)
	}
	defer transactionBinding.releaseMutationWriter()
	transaction := transactionBinding.transaction
	defer undoOnPanic(func() { _ = transaction.Rollback() })

	if err := transactionBinding.enableMutation(config); err != nil {
		return scalarMutationExecution{}, rollbackScalarMutation(transaction, err)
	}
	defer transactionBinding.close()
	ctx, endOperation, admitErr := transactionBinding.beginCall(ctx)
	if admitErr != nil {
		transactionBinding.discardMutation()
		return scalarMutationExecution{}, rollbackScalarMutation(transaction, admitErr)
	}
	defer endOperation()
	result, err = executeScalarProgramOnTransactionObserved(ctx, transaction, transactionBinding, registry, model, provider, program, observer, verified)
	if err != nil {
		transactionBinding.discardMutation()
		return scalarMutationExecution{}, rollbackScalarMutation(transaction, err)
	}
	if contextErr := ctx.Err(); contextErr != nil {
		transactionBinding.discardMutation()
		return scalarMutationExecution{}, rollbackScalarMutation(transaction, contextErr)
	}
	if err := flushMutationBinding(ctx, transaction, transactionBinding); err != nil {
		transactionBinding.discardMutation()
		return scalarMutationExecution{}, rollbackScalarMutation(transaction, err)
	}
	if commitErr := commitWithinOperation(ctx, transaction.Commit, config.faults); commitErr != nil {
		if errors.Is(commitErr, policyruntime.ErrOperationEnded) {
			_ = transaction.Rollback()
		}
		transactionBinding.discardMutation()
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationProviderFailureKind(commitErr, config.faults), 0, 0, "transaction commit failed", commitErr)
	}
	commitMutationBinding(ctx, transactionBinding)
	return result, nil
}

func validateScalarProgramProvider(provider policyir.Provider, program mutationsql.Program) error {
	if program.Provider() != provider {
		return scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "program provider does not match the application", nil)
	}
	switch provider {
	case policyir.ProviderSQLite:
		if program.TransactionRequirement() != mutationsql.SQLiteImmediateTransaction {
			return scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "SQLite program does not require an immediate transaction", nil)
		}
	case policyir.ProviderPostgreSQL:
		if program.TransactionRequirement() != mutationsql.PostgreSQLTransaction {
			return scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "PostgreSQL program has the wrong transaction requirement", nil)
		}
	default:
		return scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "mutation provider is unsupported", nil)
	}
	if operation := program.Operation(); operation != mutationir.Create && operation != mutationir.Update && operation != mutationir.Delete {
		return scalarMutationError(operation, scalarMutationInvalid, 0, 0, "program is not a root scalar create, update, or delete", nil)
	}
	if len(program.Statements()) == 0 {
		return scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "program contains no statements", nil)
	}
	return nil
}

func executeScalarProgramOnTransactionObserved(ctx context.Context, transaction *sqlx.Tx, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, program mutationsql.Program, observer scalarMutationStatementObserver, verified scalarMutationVerifiedObserver) (scalarMutationExecution, error) {
	if transaction == nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "transaction is required", nil)
	}
	if binding == nil || binding.transaction != transaction {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "transaction binding is unavailable", nil)
	}
	queryer, err := binding.queryerFor(binding.database)
	if err != nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "transaction queryer is unavailable", err)
	}
	return executeScalarProgramOnQueryerObserved(ctx, queryer, binding, registry, model, provider, program, observer, verified)
}

// executeScalarProgramOnQueryer is the no-transaction-ownership core used by
// ordinary sqlx.Tx execution and by the root-upsert attempt kernel. The caller
// must already own the exact transaction/connection boundary.
func executeScalarProgramOnQueryer(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, program mutationsql.Program, observer scalarMutationStatementObserver) (execution scalarMutationExecution, executionErr error) {
	return executeScalarProgramOnQueryerObserved(ctx, queryer, binding, registry, model, provider, program, observer, nil)
}

func executeScalarProgramOnQueryerObserved(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, program mutationsql.Program, observer scalarMutationStatementObserver, verified scalarMutationVerifiedObserver) (execution scalarMutationExecution, executionErr error) {
	defer func() {
		if executionErr == nil || binding == nil || !binding.mutation.enabled {
			return
		}
		if state, err := binding.mutationState(); err == nil {
			state.poison(ctx, executionErr)
		}
	}()
	if queryer == nil {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "transaction queryer is required", nil)
	}
	if program.RequiresConcurrencyPrecheck() {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "optimistic-concurrency program lacks a validated expectation", nil)
	}
	statements := program.Statements()
	result := scalarMutationExecution{operation: program.Operation(), statements: make([]scalarMutationStatementResult, 0, len(statements))}
	var cascade *cascadeEffects
	for index, statement := range statements {
		if contextErr := ctx.Err(); contextErr != nil {
			return scalarMutationExecution{}, contextErr
		}
		arguments, err := scalarMutationArguments(program.Operation(), uint32(index), statement, result.statements)
		if err != nil {
			return scalarMutationExecution{}, err
		}
		if statement.Role() == mutationsql.ApplyDelete {
			if cascade, err = captureScalarCascade(ctx, queryer, binding, registry, model, provider, result); err != nil {
				return scalarMutationExecution{}, err
			}
		}
		if err := lockScalarWriteReferences(ctx, queryer, binding, registry, model, provider, program, uint32(index), statement, result); err != nil {
			return scalarMutationExecution{}, err
		}
		row, err := queryMutationStatement(ctx, queryer, binding, registry, model, provider, program.Operation(), uint32(index), statement, arguments)
		if err != nil {
			return scalarMutationExecution{}, err
		}
		if err := result.record(program, row); err != nil {
			return scalarMutationExecution{}, err
		}
		if err := recordScalarHistory(ctx, binding, registry, model, program, result, row); err != nil {
			return scalarMutationExecution{}, err
		}
		if row.role == mutationsql.ApplyDelete {
			if err := recordAppliedScalarCascadeHistory(ctx, queryer, binding, registry, provider, cascade); err != nil {
				return scalarMutationExecution{}, err
			}
		}
		if observer != nil {
			if err := observer(ctx, binding, uint32(index), result); err != nil {
				return scalarMutationExecution{}, err
			}
		}
	}
	if err := commitScalarMutationExecution(ctx, binding, registry, model, program, result, verified); err != nil {
		return scalarMutationExecution{}, err
	}
	if err := commitScalarCascade(ctx, queryer, binding, registry, provider, cascade); err != nil {
		return scalarMutationExecution{}, err
	}
	return result, nil
}
