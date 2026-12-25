package worker

import (
	"context"
	"errors"
	"time"

	"github.com/eleven-am/golem/go/internal/observeexec"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

// StorageRetry decides whether a failed storage setup attempt is worth
// retrying. It is only consulted for failures that are not permanent.
type StorageRetry struct {
	transient providerfault.Classifier
}

// RetryEveryFailure retries any failure that is not permanent. It suits a
// worker that must outlast a database that is briefly unavailable.
func RetryEveryFailure() StorageRetry {
	return StorageRetry{}
}

// RetryClassifiedTransient retries only failures the provider classifies as
// interference, such as a locked SQLite database, or as unavailable, such as a
// PostgreSQL connection failure. An unclassified failure ends
// setup at once. A classified failure that never clears keeps the caller
// waiting until its context ends, so callers should pass a deadline.
func RetryClassifiedTransient(faults providerfault.Classifier) StorageRetry {
	return StorageRetry{transient: faults}
}

func (retry StorageRetry) accepts(err error) bool {
	if retry.transient == nil {
		return true
	}
	kind := retry.transient.ClassifyProviderFault(err)
	return kind == providerfault.Interference || kind == providerfault.Unavailable
}

// EnsureStorage creates or verifies the worker's durable job storage, waiting
// out failures that retry accepts with the worker's retry backoff. Every
// failed attempt emits a schema failure observation. Storage that needs an
// upgrade or is unrecognised is permanent and fails at once under every rule.
// It returns nil on success. Otherwise it returns the store error that ended
// setup: the permanent or unretryable failure, or the last failure seen when
// ctx ended.
func (worker *Worker) EnsureStorage(ctx context.Context, observer observe.Observer, retry StorageRetry) error {
	for failures := 1; ; failures++ {
		started := time.Now()
		err := worker.store.EnsureSchema(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || permanentStorageFailure(err) || !retry.accepts(err) {
			return err
		}
		observeexec.EmitQueue(observer, worker.provider, schemaQueueType, observe.PhaseApply, observe.OutcomeFailure, observe.ReasonProvider, failures, time.Since(started))
		if !waitForRetry(ctx, retryDelay(worker.limits, failures)) {
			return err
		}
	}
}

func permanentStorageFailure(err error) bool {
	return errors.Is(err, queueprovider.ErrStorageUpgradeRequired) || errors.Is(err, queueprovider.ErrStorageUnrecognized)
}

// retryDelay is the wait after the given number of consecutive store failures:
// one poll interval plus capped exponential backoff.
func retryDelay(limits queue.Limits, failures int) time.Duration {
	return limits.PollInterval + (queue.Backoff{Base: limits.PollInterval, Cap: 30 * time.Second}).Delay(failures)
}
