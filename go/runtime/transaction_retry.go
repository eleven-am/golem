package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

func transactionBeginOptions(provider policyir.Provider, isolation golem.IsolationLevel) *sql.TxOptions {
	if provider == policyir.ProviderPostgreSQL && isolation == golem.Serializable {
		return &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	return nil
}

func transactionBeginError(scope string, err error, faults providerfault.Classifier) error {
	if stale := staleGenerationRefusal(err); stale != nil {
		return stale
	}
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

func readFaultCode(err error, faults providerfault.Classifier) golem.ErrorCode {
	if providerInterference(err, faults) {
		return golem.CodeConflict
	}
	return golem.CodeBadUserInput
}
