package worker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/eleven-am/golem/go/internal/observeexec"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

func (worker *Worker) start(ctx context.Context, record queueprovider.Record, claimedAt time.Time, observer observe.Observer, handlers *sync.WaitGroup) {
	registration, found := worker.registry.Lookup(record.Type)
	if !found {
		worker.release(ctx, observer, record)
		return
	}
	worker.mutex.Lock()
	worker.active++
	if record.Priority == int(queue.PriorityNormal) {
		worker.normalActive++
	}
	worker.inflight[record.Type]++
	worker.mutex.Unlock()
	handlers.Add(1)
	go func() {
		defer worker.finish(record.Type, record.Priority, handlers)
		worker.run(ctx, record, claimedAt, registration, observer)
	}()
}

func (worker *Worker) finish(typeName string, priority int, handlers *sync.WaitGroup) {
	worker.mutex.Lock()
	worker.active--
	if priority == int(queue.PriorityNormal) {
		worker.normalActive--
	}
	worker.inflight[typeName]--
	worker.mutex.Unlock()
	handlers.Done()
	worker.Wake()
}

func (worker *Worker) run(ctx context.Context, record queueprovider.Record, claimedAt time.Time, registration queue.Registration, observer observe.Observer) {
	if record.Finalize {
		code, reason := finalizeCode(record)
		worker.failJob(ctx, observer, record, code, reason, 0, claimedAt.Add(worker.limits.LeaseDuration))
		return
	}
	if record.CancelRequested {
		changed := worker.finalize(ctx, observer, record, func(book context.Context) (bool, error) {
			return worker.store.MarkCanceled(book, record.ID, record.LeaseToken, codeCanceled)
		})
		if changed {
			worker.emit(observer, record, observe.PhaseCancel, observe.OutcomeCancelled, observe.ReasonNone, 0)
		}
		return
	}
	handlerContext, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	handlerContext, stopTimeout := context.WithTimeout(handlerContext, registration.Timeout)
	defer stopTimeout()

	type handlerResult struct {
		err   error
		cause error
	}
	started := time.Now()
	worker.emit(observer, record, observe.PhaseStart, observe.OutcomeSuccess, observe.ReasonNone, 0)
	done := make(chan handlerResult, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				done <- handlerResult{err: fmt.Errorf("%w: %v", errHandlerPanic, recovered), cause: context.Cause(handlerContext)}
			}
		}()
		err := registration.Handle(handlerContext, record.Payload, queue.Meta{
			ID: queue.JobID(record.ID), Priority: queue.Priority(record.Priority), Attempt: int(record.AttemptCount),
			MaxAttempts: int(record.MaxAttempts), EnqueuedAt: record.EnqueuedAt,
		})
		done <- handlerResult{err: err, cause: context.Cause(handlerContext)}
	}()

	renewEvery := worker.limits.LeaseDuration / 3
	if renewEvery < time.Millisecond {
		renewEvery = time.Millisecond
	}
	ticker := time.NewTicker(renewEvery)
	defer ticker.Stop()
	renewalChannel := ticker.C

	var graceTimer *time.Timer
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()
	var grace <-chan time.Time
	startGrace := func() {
		if graceTimer == nil {
			graceTimer = time.NewTimer(worker.limits.AbandonGrace)
			grace = graceTimer.C
		}
	}
	deadline := handlerContext.Done()
	canceled := false
	lost := false
	leaseUntil := claimedAt.Add(worker.limits.LeaseDuration)

	for {
		select {
		case result := <-done:
			if lost || (result.err != nil && errors.Is(result.cause, errShutdown)) {
				return
			}
			if errors.Is(result.cause, context.DeadlineExceeded) {
				result.err = context.DeadlineExceeded
			}
			worker.record(ctx, observer, record, registration, result.err, result.cause, canceled, time.Since(started), leaseUntil)
			return
		case <-deadline:
			deadline = nil
			startGrace()
		case <-grace:
			cause := context.Cause(handlerContext)
			if lost || errors.Is(cause, errShutdown) || errors.Is(cause, ErrLeaseLost) {
				return
			}
			worker.record(ctx, observer, record, registration, cause, cause, canceled, time.Since(started), leaseUntil)
			return
		case <-renewalChannel:
			attempted := time.Now()
			renewal, err := worker.renew(ctx, record, leaseUntil)
			if err == nil && renewal.Renewed {
				leaseUntil = attempted.Add(worker.limits.LeaseDuration)
			}
			if err != nil && time.Now().Before(leaseUntil) {
				continue
			}
			if err != nil || !renewal.Renewed {
				lost = true
				renewalChannel = nil
				cancel(ErrLeaseLost)
				startGrace()
				continue
			}
			if renewal.CancelRequested && !canceled {
				canceled = true
				cancel(ErrCanceled)
			}
		}
	}
}

func (worker *Worker) renew(ctx context.Context, record queueprovider.Record, leaseUntil time.Time) (queueprovider.Renewal, error) {
	book, cancel := context.WithDeadline(context.WithoutCancel(ctx), leaseUntil)
	defer cancel()
	return worker.store.Renew(book, record.ID, record.LeaseToken, worker.limits.LeaseDuration)
}

func (worker *Worker) record(ctx context.Context, observer observe.Observer, record queueprovider.Record, registration queue.Registration, err, cause error, canceled bool, duration time.Duration, leaseUntil time.Time) {
	if canceled {
		changed := worker.finalize(ctx, observer, record, func(book context.Context) (bool, error) {
			return worker.store.MarkCanceled(book, record.ID, record.LeaseToken, codeCanceled)
		})
		if changed {
			worker.emit(observer, record, observe.PhaseCancel, observe.OutcomeCancelled, observe.ReasonNone, duration)
		}
		return
	}
	outcome := queue.Classify(err)
	switch {
	case outcome.Resolution == queue.ResolutionSucceeded:
		changed := worker.finalize(ctx, observer, record, func(book context.Context) (bool, error) {
			return worker.store.Succeed(book, record.ID, record.LeaseToken, outcome.Code)
		})
		if changed {
			worker.emit(observer, record, observe.PhaseFinish, observe.OutcomeSuccess, observe.ReasonNone, duration)
		}
	case outcome.Resolution == queue.ResolutionFailed:
		worker.failJob(ctx, observer, record, codeTerminal, observationReason(err, cause), duration, leaseUntil)
	case !outcome.Uncounted && record.AttemptCount >= record.MaxAttempts:
		worker.failJob(ctx, observer, record, codeAttemptsExhausted, observe.ReasonLimit, duration, leaseUntil)
	default:
		delay := outcome.Delay
		if !outcome.Scheduled {
			delay = registration.Backoff.Delay(int(record.AttemptCount))
		}
		code := codeRetry
		if errors.Is(err, errHandlerPanic) {
			code = codePanic
		}
		changed := worker.finalize(ctx, observer, record, func(book context.Context) (bool, error) {
			return worker.store.RetryAt(book, record.ID, record.LeaseToken, delay.Truncate(time.Microsecond), code, outcome.Uncounted)
		})
		if changed {
			worker.emit(observer, record, observe.PhaseRetry, observe.OutcomeRetrying, observationReason(err, cause), duration)
		}
	}
}

func observationReason(err, cause error) observe.Reason {
	switch {
	case errors.Is(cause, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return observe.ReasonTimeout
	case errors.Is(err, errHandlerPanic):
		return observe.ReasonPanic
	default:
		return observe.ReasonNone
	}
}

func (worker *Worker) emit(observer observe.Observer, record queueprovider.Record, phase observe.Phase, outcome observe.Outcome, reason observe.Reason, duration time.Duration) {
	observeexec.EmitQueue(observer, worker.provider, record.Type, phase, outcome, reason, int(record.AttemptCount), duration)
}

func (worker *Worker) runObserver() (observe.Observer, func()) {
	if worker.observer == nil {
		return nil, func() {}
	}
	dispatcher, err := observe.NewDispatcher(worker.observer, observe.DispatcherConfig{})
	if err != nil {
		return nil, func() {}
	}
	return dispatcher, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_ = dispatcher.Shutdown(ctx)
	}
}

func (worker *Worker) release(ctx context.Context, observer observe.Observer, record queueprovider.Record) {
	worker.finalize(ctx, observer, record, func(book context.Context) (bool, error) {
		return worker.store.Release(book, record.ID, record.LeaseToken)
	})
}

// finalize runs one durable transition on a context shutdown cannot cancel, so
// completion bookkeeping survives the cancellation that ended the handler.
func (worker *Worker) finalize(ctx context.Context, observer observe.Observer, record queueprovider.Record, transition func(context.Context) (bool, error)) bool {
	book, cancel := worker.bookkeeping(ctx)
	defer cancel()
	started := time.Now()
	changed, err := transition(book)
	if err != nil {
		worker.emit(observer, record, observe.PhaseCommit, observe.OutcomeFailure, observe.ReasonProvider, time.Since(started))
		return false
	}
	return changed
}

func (worker *Worker) bookkeeping(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), worker.limits.LeaseDuration)
}
