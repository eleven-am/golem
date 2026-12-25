package worker

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/eleven-am/golem/go/internal/observeexec"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

// Run owns the claim loop for the lifetime of ctx. It returns on cancellation
// or on an unrecoverable failure: invalid configuration, or storage that
// requires an upgrade, is unrecognised, or sits on a closed database. Other
// store failures are retried rather than ending the worker. Handlers that ignore their context may still
// be running when Run returns: Go cannot kill a goroutine, so shutdown requests
// termination and then stops waiting.
func (worker *Worker) Run(ctx context.Context) error {
	if worker == nil || ctx == nil {
		return queue.Fail(queue.CodeConfigInvalid, "worker and context are required")
	}
	if !worker.running.CompareAndSwap(false, true) {
		return queue.Fail(queue.CodeWorkerRunning, "worker is already running")
	}
	defer worker.running.Store(false)
	runObserver, stopObserver := worker.runObserver()
	defer stopObserver()
	var handlers sync.WaitGroup
	handlerContext, cancelHandlers := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancelHandlers(nil)
	if ready, err := worker.ensureSchema(ctx, runObserver); !ready {
		return err
	}
	storeFailures := 0
	retentionFailures := 0
	nextRetention := time.Time{}
	for {
		if ctx.Err() != nil {
			worker.awaitHandlers(&handlers, cancelHandlers)
			return nil
		}
		var claimed int
		var err error
		now := time.Now()
		if worker.limits.RetentionEnabled() && !now.Before(nextRetention) {
			started := time.Now()
			_, retentionErr := worker.store.RunRetention(ctx, queueprovider.RetentionPolicy{
				OlderThan: now.Add(-worker.limits.RetentionAge), MaxRows: worker.limits.RetentionRows,
				States: []queueprovider.State{queueprovider.StateSucceeded, queueprovider.StateFailed, queueprovider.StateCanceled},
			})
			if retentionErr != nil {
				retentionFailures++
				observeexec.EmitQueue(runObserver, worker.provider, retentionQueueType, observe.PhaseApply, observe.OutcomeFailure, observe.ReasonProvider, retentionFailures, time.Since(started))
				nextRetention = now.Add(worker.retryDelay(retentionFailures))
			} else {
				retentionFailures = 0
				nextRetention = now.Add(worker.limits.RetentionEvery)
			}
		}
		claimed, err = worker.dispatch(ctx, handlerContext, runObserver, &handlers)
		if err == nil && claimed != 0 {
			storeFailures = 0
			continue
		}
		if err != nil {
			storeFailures++
			if worker.waitForRetry(ctx, worker.retryDelay(storeFailures)) {
				continue
			}
			worker.awaitHandlers(&handlers, cancelHandlers)
			return nil
		}
		storeFailures = 0
		if !worker.idle(ctx) {
			worker.awaitHandlers(&handlers, cancelHandlers)
			return nil
		}
	}
}

// ensureSchema prepares durable job storage, retrying transient store failures
// with backoff until it succeeds or ctx ends. It reports ready when the worker
// may start claiming. Storage that needs an upgrade or is unrecognised is
// permanent and is returned as a failure; cancellation yields (false, nil).
func (worker *Worker) ensureSchema(ctx context.Context, observer observe.Observer) (bool, error) {
	for failures := 1; ; failures++ {
		started := time.Now()
		err := worker.store.EnsureSchema(ctx)
		if err == nil {
			return true, nil
		}
		if ctx.Err() != nil {
			return false, nil
		}
		if errors.Is(err, queueprovider.ErrStorageUpgradeRequired) || errors.Is(err, queueprovider.ErrStorageUnrecognized) || errors.Is(err, sql.ErrConnDone) {
			return false, queue.Fail(queue.CodeStoreFailure, "durable job storage is unavailable: %v", err)
		}
		observeexec.EmitQueue(observer, worker.provider, schemaQueueType, observe.PhaseApply, observe.OutcomeFailure, observe.ReasonProvider, failures, time.Since(started))
		if !worker.waitForRetry(ctx, worker.retryDelay(failures)) {
			return false, nil
		}
	}
}

// retryDelay is the wait after the given number of consecutive store failures:
// one poll interval plus capped exponential backoff.
func (worker *Worker) retryDelay(failures int) time.Duration {
	return worker.limits.PollInterval + (queue.Backoff{Base: worker.limits.PollInterval, Cap: 30 * time.Second}).Delay(failures)
}

func (worker *Worker) idle(ctx context.Context) bool {
	return worker.idleFor(ctx, worker.limits.PollInterval)
}

func (worker *Worker) idleFor(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-worker.wake:
		return true
	case <-timer.C:
		return true
	}
}

func (worker *Worker) waitForRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (worker *Worker) awaitHandlers(handlers *sync.WaitGroup, cancel context.CancelCauseFunc) {
	done := make(chan struct{})
	go func() {
		handlers.Wait()
		close(done)
	}()
	timer := time.NewTimer(worker.limits.ShutdownGrace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		cancel(errShutdown)
		abandon := time.NewTimer(worker.limits.AbandonGrace)
		defer abandon.Stop()
		select {
		case <-done:
		case <-abandon.C:
		}
	}
}
