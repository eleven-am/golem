package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	"github.com/eleven-am/golem/go/observe"
	"github.com/jmoiron/sqlx"
)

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
	binding.releaseMutationWriter()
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
