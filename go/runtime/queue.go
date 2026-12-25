package runtime

import (
	"context"
	"fmt"
	"time"

	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	queueworker "github.com/eleven-am/golem/go/internal/queue/worker"
	"github.com/eleven-am/golem/go/queue"
)

// QueueConfig enables the durable job queue for one application. The registry
// is the complete set of job types this process is willing to execute.
type QueueConfig struct {
	// Registry holds the job types this process runs. It is required. Open clones
	// it, so register every type, including those whose handlers capture the
	// application, before calling Open.
	Registry *queue.Registry
	// Limits bounds the worker and job storage. Zero fields select the queue
	// package defaults.
	Limits queue.Limits
	// Resources declares fleet-wide concurrency budgets shared by job types. Nil
	// declares none.
	Resources []queue.Resource
	// SemanticReconcileInterval schedules a periodic full reconciliation of each
	// semantic index. Zero disables it; otherwise it must be a whole number of
	// microseconds between one minute and 24 hours, or Open fails with
	// CodeConfigInvalid.
	SemanticReconcileInterval time.Duration
}

func (app *App[P, A]) initializeQueueRuntime(ctx context.Context, config *QueueConfig, declared []JobFailed[P, A]) error {
	if config == nil {
		_, err := app.failedCallbacks(nil, declared, nil)
		return err
	}
	if config.Registry == nil {
		return queue.Fail(queue.CodeConfigInvalid, "queue registry is required")
	}
	reconcileInterval := config.SemanticReconcileInterval
	if reconcileInterval != 0 && (reconcileInterval < time.Minute || reconcileInterval > 24*time.Hour || reconcileInterval%time.Microsecond != 0) {
		return queue.Fail(queue.CodeConfigInvalid, "semantic reconcile interval must be microsecond-exact and within 1m..24h")
	}
	store, err := app.queueStoreFor()
	if err != nil {
		return queue.Fail(queue.CodeConfigInvalid, "durable job storage is unavailable: %v", err)
	}
	registry := config.Registry.Clone()
	if len(app.semantic.IndexRefs()) > 0 {
		if err := app.registerSemanticJobs(registry); err != nil {
			return err
		}
	}
	callbacks, err := app.failedCallbacks(config, declared, registry)
	if err != nil {
		return err
	}
	worker, err := queueworker.New(store, registry, config.Limits, app.eventProvider, app.observer, app.failJob(callbacks), config.Resources...)
	if err != nil {
		return err
	}
	operator, err := queueworker.NewOperator(store, app.eventProvider, app.observer)
	if err != nil {
		return err
	}
	if err := queueworker.EnsureStorage(ctx, store, config.Limits.Resolved(), app.observer, app.eventProvider, queueworker.RetryClassifiedTransient(app.backend)); err != nil {
		return queue.Fail(queue.CodeStoreFailure, "create durable job storage: %v", err)
	}
	app.queueStore = store
	app.queueWorker = worker
	app.queueOperator = operator
	app.queueLimits = config.Limits.Resolved()
	app.semanticReconcileInterval = reconcileInterval
	return nil
}

func (app *App[P, A]) queueStoreFor() (queueprovider.Store, error) {
	namespace, ok := app.registry.PhysicalSystemNamespace(app.eventProvider)
	if !ok || namespace == "" {
		return nil, fmt.Errorf("queue system namespace is absent")
	}
	return app.backend.QueueStoreAt(app.database, namespace, app.reviewedUnmanaged)
}

// RunQueueWorker owns the durable job worker for the lifetime of ctx. Open
// performs no background work, and a second concurrent call is refused with
// CodeWorkerRunning. On cancellation, claimed-but-unstarted jobs are released
// immediately and running handlers are given the configured shutdown grace;
// because Go cannot kill a goroutine, a handler that ignores its context may
// still be running when this returns.
func (app *App[P, A]) RunQueueWorker(ctx context.Context) error {
	if app == nil || ctx == nil || app.queueWorker == nil {
		return queue.Fail(queue.CodeConfigInvalid, "queue worker is not configured")
	}
	if !app.queueRunning.CompareAndSwap(false, true) {
		return queue.Fail(queue.CodeWorkerRunning, "queue worker is already running")
	}
	defer app.queueRunning.Store(false)
	return app.queueWorker.Run(ctx)
}

// ReconfigureQueue applies plan to the live worker's concurrency, claim batch,
// per-type caps and resource capacities and returns the resulting plan status.
// A zero Concurrency or ClaimBatch, and any job type or resource the plan
// omits, keeps its active value. A refused plan changes nothing
// and returns CodeConfigInvalid, which is also returned when the queue is not
// configured. The plan is held in memory only and works whether or not
// RunQueueWorker is running.
func (app *App[P, A]) ReconfigureQueue(ctx context.Context, plan queue.Plan) (queue.PlanStatus, error) {
	if app == nil || ctx == nil || app.queueWorker == nil {
		return queue.PlanStatus{}, queue.Fail(queue.CodeConfigInvalid, "queue worker is not configured")
	}
	return app.queueWorker.Apply(ctx, plan)
}

// QueuePlan returns the worker plan currently in effect, or CodeConfigInvalid
// when the queue is not configured.
func (app *App[P, A]) QueuePlan() (queue.PlanStatus, error) {
	if app == nil || app.queueWorker == nil {
		return queue.PlanStatus{}, queue.Fail(queue.CodeConfigInvalid, "queue worker is not configured")
	}
	return app.queueWorker.Plan(), nil
}

// QueueOperator returns the durable job control surface, or nil when the queue
// is not configured.
func (app *App[P, A]) QueueOperator() queue.Operator {
	if app == nil {
		return nil
	}
	return app.queueOperator
}

// Enqueue durably records one job on the application's connection pool and
// nudges an idle in-process worker.
func (app *App[P, A]) Enqueue(ctx context.Context, pending queue.Pending) (queue.JobID, error) {
	stored, err := app.enqueueOn(ctx, nil, pending)
	if err != nil {
		return "", err
	}
	app.queueWorker.Wake()
	return queue.JobID(stored.ID), nil
}

// CallerTxEnqueue records one job on the caller transaction's executor, so the
// job row commits and rolls back with the domain write. The in-process worker
// is nudged when the transaction commits, never when the row is written.
func CallerTxEnqueue[P, A any](ctx context.Context, transaction *CallerTx[P, A], pending queue.Pending) (queue.JobID, error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (queue.JobID, error) {
		if transaction == nil || transaction.caller == nil {
			return "", queue.Fail(queue.CodeConfigInvalid, "caller transaction is unavailable")
		}
		return txEnqueue(ctx, transaction.caller.app, transaction.caller.executor, pending)
	})
}

// SystemTxEnqueue is the unrestricted equivalent of CallerTxEnqueue.
func SystemTxEnqueue[P, A any](ctx context.Context, transaction *SystemTx[P, A], pending queue.Pending) (queue.JobID, error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (queue.JobID, error) {
		if transaction == nil || transaction.system.app == nil {
			return "", queue.Fail(queue.CodeConfigInvalid, "system transaction is unavailable")
		}
		return txEnqueue(ctx, transaction.system.app, transaction.system.executor, pending)
	})
}

func txEnqueue[P, A any](ctx context.Context, app *App[P, A], binding *executionBinding, pending queue.Pending) (queue.JobID, error) {
	if app == nil || app.queueStore == nil {
		return "", queue.Fail(queue.CodeConfigInvalid, "queue is not configured")
	}
	if callErr := binding.requireAdmitted(ctx); callErr != nil {
		return "", callErr
	}
	if _, err := binding.queryerFor(app.database); err != nil {
		return "", queue.Fail(queue.CodeConfigInvalid, "transactional enqueue requires a transaction-bound executor")
	}
	executor, ok := binding.executor.(queueprovider.Executor)
	if !ok || !binding.scoped {
		return "", queue.Fail(queue.CodeConfigInvalid, "transactional enqueue requires a transaction-bound executor")
	}
	stored, err := app.enqueueOn(ctx, executor, pending)
	if err != nil {
		return "", err
	}
	binding.afterCommit(app.queueWorker.Wake)
	return queue.JobID(stored.ID), nil
}

// CallerTxCancelJob requests cancellation of job id inside transaction, so the
// request commits or rolls back with the transaction's other writes. It reports
// whether the job changed. A job that has not started is cancelled at once; a
// running job is told at its next lease renewal and may finish first. Cancel only
// an id read in the same transaction from a row the caller may read. It fails
// with CodeConfigInvalid when the queue is not configured.
func CallerTxCancelJob[P, A any](ctx context.Context, transaction *CallerTx[P, A], id queue.JobID) (bool, error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (bool, error) {
		if transaction == nil || transaction.caller == nil {
			return false, queue.Fail(queue.CodeConfigInvalid, "caller transaction is unavailable")
		}
		return txCancelJob(ctx, transaction.caller.app, transaction.caller.executor, id)
	})
}

// SystemTxCancelJob is the unrestricted equivalent of CallerTxCancelJob.
func SystemTxCancelJob[P, A any](ctx context.Context, transaction *SystemTx[P, A], id queue.JobID) (bool, error) {
	return transactionOperation(ctx, transaction.binding(), func(ctx context.Context) (bool, error) {
		if transaction == nil || transaction.system.app == nil {
			return false, queue.Fail(queue.CodeConfigInvalid, "system transaction is unavailable")
		}
		return txCancelJob(ctx, transaction.system.app, transaction.system.executor, id)
	})
}

func txCancelJob[P, A any](ctx context.Context, app *App[P, A], binding *executionBinding, id queue.JobID) (bool, error) {
	if app == nil || app.queueStore == nil {
		return false, queue.Fail(queue.CodeConfigInvalid, "queue is not configured")
	}
	if callErr := binding.requireAdmitted(ctx); callErr != nil {
		return false, callErr
	}
	executor, err := binding.transactionFor(app.database)
	if err != nil {
		return false, queue.Fail(queue.CodeConfigInvalid, "transactional cancel requires a transaction-bound executor")
	}
	value := string(id)
	if err := queueprovider.ValidateOperatorIDs([]string{value}); err != nil {
		return false, queue.Fail(queue.CodeConfigInvalid, "%v", err)
	}
	result, err := app.queueStore.Cancel(ctx, executor, value)
	if err != nil {
		if providerInterference(err, app.backend) {
			return false, transactionConflict("cancel job conflicted with another transaction", err)
		}
		return false, queue.Fail(queue.CodeStoreFailure, "cancel job %s: %v", id, err)
	}
	binding.afterCommit(func() { queueworker.EmitCanceled(app.observer, app.eventProvider, result) })
	return result.Changed, nil
}

func (app *App[P, A]) enqueueOn(ctx context.Context, executor queueprovider.Executor, pending queue.Pending) (queueprovider.EnqueueResult, error) {
	if app == nil || ctx == nil || app.queueStore == nil {
		return queueprovider.EnqueueResult{}, queue.Fail(queue.CodeConfigInvalid, "queue is not configured")
	}
	if pending.TypeName() == "" {
		return queueprovider.EnqueueResult{}, queue.Fail(queue.CodePayloadInvalid, "pending job was not constructed by a registered type")
	}
	payload := pending.Payload()
	if len(payload) > app.queueLimits.MaxPayloadBytes {
		return queueprovider.EnqueueResult{}, queue.Fail(queue.CodePayloadInvalid, "job type %q payload is %d bytes, above %d", pending.TypeName(), len(payload), app.queueLimits.MaxPayloadBytes)
	}
	identity, err := queueprovider.NewIdentifier()
	if err != nil {
		return queueprovider.EnqueueResult{}, queue.Fail(queue.CodeStoreFailure, "job identity: %v", err)
	}
	stored, err := app.queueStore.Enqueue(ctx, executor, queueprovider.EnqueueRequest{
		ID: identity, Priority: int(pending.Priority()), Type: pending.TypeName(), Payload: payload,
		MaxAttempts: pending.MaxAttempts(), Delay: pending.Delay().Truncate(time.Microsecond),
		DedupeKey: pending.DedupeKey(), ExclusiveKey: pending.ExclusiveKey(),
	})
	if err != nil {
		if providerInterference(err, app.backend) {
			return queueprovider.EnqueueResult{}, transactionConflict("enqueue conflicted with another transaction", err)
		}
		return queueprovider.EnqueueResult{}, queue.Fail(queue.CodeStoreFailure, "enqueue job type %q: %v", pending.TypeName(), err)
	}
	return stored, nil
}
