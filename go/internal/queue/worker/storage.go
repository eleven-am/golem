package worker

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/observeexec"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

// StorageRetry decides whether a failed storage setup attempt is worth
// retrying. It is only consulted for failures that are not permanent.
type StorageRetry func(err error) bool

// RetryEveryFailure retries any failure that is not permanent. It suits a
// worker that must outlast a database that is briefly unavailable.
func RetryEveryFailure() StorageRetry {
	return func(error) bool { return true }
}

// RetryClassifiedTransient retries only failures the provider classifies as
// interference, such as a locked SQLite database. An unclassified failure ends
// setup at once so a caller without a deadline is never held indefinitely.
func RetryClassifiedTransient(faults providerfault.Classifier) StorageRetry {
	return func(err error) bool {
		return faults != nil && faults.ClassifyProviderFault(err) == providerfault.Interference
	}
}

// EnsureStorage creates or verifies durable job storage, waiting out failures
// that retry accepts with the worker's retry backoff. Every failed attempt
// emits a schema failure observation. Storage that needs an upgrade, is
// unrecognised, or sits on a closed database is permanent and fails at once
// under every rule. It returns nil on success. Otherwise it returns the store
// error that ended setup: the permanent or unretryable failure, or the last
// failure seen when ctx ended.
func EnsureStorage(ctx context.Context, store queueprovider.Store, limits queue.Limits, observer observe.Observer, provider golem.Provider, retry StorageRetry) error {
	for failures := 1; ; failures++ {
		started := time.Now()
		err := store.EnsureSchema(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || permanentStorageFailure(err) || !retry(err) {
			return err
		}
		observeexec.EmitQueue(observer, provider, schemaQueueType, observe.PhaseApply, observe.OutcomeFailure, observe.ReasonProvider, failures, time.Since(started))
		if !waitForRetry(ctx, retryDelay(limits, failures)) {
			return err
		}
	}
}

func permanentStorageFailure(err error) bool {
	return errors.Is(err, queueprovider.ErrStorageUpgradeRequired) || errors.Is(err, queueprovider.ErrStorageUnrecognized) || errors.Is(err, sql.ErrConnDone)
}

// retryDelay is the wait after the given number of consecutive store failures:
// one poll interval plus capped exponential backoff.
func retryDelay(limits queue.Limits, failures int) time.Duration {
	return limits.PollInterval + (queue.Backoff{Base: limits.PollInterval, Cap: 30 * time.Second}).Delay(failures)
}
