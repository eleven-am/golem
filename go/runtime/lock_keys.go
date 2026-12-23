package runtime

import (
	"context"
	"fmt"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/mutation/rowlock"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

const lockKeysOperation = "lockKeys"

// CallerTxLockKeys takes application lock keys inside transaction, holding them
// until it ends, so transactions that lock the same key run one at a time. On
// PostgreSQL a lock that conflicts or whose wait is cancelled fails with
// CodeConflict; on SQLite it takes no lock. An
// invalid key is refused with CodeBadUserInput.
func CallerTxLockKeys[P, A any](ctx context.Context, transaction *CallerTx[P, A], keys ...golem.LockKey) error {
	return operationErr(transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (struct{}, error) {
		if transaction == nil || transaction.caller == nil {
			return struct{}{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: caller transaction is unavailable")
		}
		return struct{}{}, lockKeys(ctx, transaction.caller.app, transaction.caller.executor, keys)
	}))
}

// SystemTxLockKeys is the unrestricted equivalent of CallerTxLockKeys.
func SystemTxLockKeys[P, A any](ctx context.Context, transaction *SystemTx[P, A], keys ...golem.LockKey) error {
	return operationErr(transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (struct{}, error) {
		if transaction == nil || transaction.system.app == nil {
			return struct{}{}, fmt.Errorf("P4_RUNTIME_TRANSACTION: system transaction is unavailable")
		}
		return struct{}{}, lockKeys(ctx, transaction.system.app, transaction.system.executor, keys)
	}))
}

func operationErr(_ struct{}, err error) error { return err }

type lockKeysFailure struct{ cause error }

func (failure *lockKeysFailure) Error() string {
	return "P4_RUNTIME_LOCK_KEYS: lock keys could not be acquired"
}

func (failure *lockKeysFailure) Unwrap() error { return failure.cause }

func lockKeys[P, A any](ctx context.Context, app *App[P, A], binding *executionBinding, keys []golem.LockKey) error {
	if callErr := binding.requireAdmitted(ctx); callErr != nil {
		return callErr
	}
	ordered := make([]rowlock.Key, len(keys))
	for index, key := range keys {
		identity, err := golem.RuntimeLockKeyIdentity(key)
		if err != nil {
			return golem.RuntimeOperationError(golem.CodeBadUserInput, lockKeysOperation, golem.ModelID{}, golem.FieldID{}, "lock key is invalid", err)
		}
		ordered[index] = rowlock.AppKey(identity)
	}
	if binding.rowLocks() == nil {
		return fmt.Errorf("P4_RUNTIME_TRANSACTION: lock keys require a transaction-bound executor")
	}
	if app.provider != policyir.ProviderPostgreSQL || len(ordered) == 0 {
		return nil
	}
	queryer, err := binding.queryerFor(app.database)
	if err != nil {
		return err
	}
	err = binding.lockSession(queryer, app.registry, app.provider, app.mutationLimits.statementParameters).LockApp(ctx, ordered)
	if err == nil {
		return nil
	}
	if contextErr := ctx.Err(); contextErr != nil {
		return golem.RuntimeOperationError(golem.CodeConflict, lockKeysOperation, golem.ModelID{}, golem.FieldID{}, "lock key wait was cancelled", contextErr)
	}
	switch mutationupsert.ClassifyProviderFault(err, app.backend) {
	case providerfault.Interference:
		return golem.RuntimeOperationError(golem.CodeConflict, lockKeysOperation, golem.ModelID{}, golem.FieldID{}, "lock key conflicted with another transaction", err)
	default:
		return &lockKeysFailure{cause: err}
	}
}
