package runtime

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
)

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
