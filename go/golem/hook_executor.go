package golem

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/queue"
)

// HookExecutor is an opaque capability for Golem operations on the exact
// transaction that is running a transaction-after mutation hook. It contains
// no database or SQL handle and is absent from after-commit results.
type HookExecutor struct {
	execute func(context.Context, RuntimeHookExecutorRequest) (RuntimeHookExecutorResult, error)
}

// RuntimeHookExecutor constructs the runtime-owned capability. Generated and
// application code consume it only through the typed Hook*Row helpers below.
func RuntimeHookExecutor(execute func(context.Context, RuntimeHookExecutorRequest) (RuntimeHookExecutorResult, error)) HookExecutor {
	return HookExecutor{execute: execute}
}

// RuntimeHookExecutorOperation identifies the operation of a hook executor
// request. It is used by the golem runtime; applications do not use it directly.
type RuntimeHookExecutorOperation uint8

const (
	RuntimeHookExecutorFindManyOperation RuntimeHookExecutorOperation = iota + 1
	RuntimeHookExecutorCreateOperation
	RuntimeHookExecutorUpdateOperation
	RuntimeHookExecutorDeleteOperation
	RuntimeHookExecutorUpsertOperation
	RuntimeHookExecutorUpdateManyOperation
	RuntimeHookExecutorDeleteManyOperation
	RuntimeHookExecutorEnqueueOperation
)

// RuntimeHookExecutorRequest is the immutable model-erased runtime ABI.
type RuntimeHookExecutorRequest struct {
	operation RuntimeHookExecutorOperation
	model     ModelID
	read      *FrozenReadRequest
	input     *FrozenMutationInput
	update    *FrozenMutationInput
	target    *FrozenMutationTarget
	predicate *FrozenPredicate
	pending   *queue.Pending
}

// RuntimeHookExecutorFindMany builds a hook executor request that reads rows
// with request. It is called by HookFindManyRows; applications do not call it
// directly.
func RuntimeHookExecutorFindMany(request FrozenReadRequest) RuntimeHookExecutorRequest {
	copy := request
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorFindManyOperation, model: request.ModelID(), read: &copy}
}

// RuntimeHookExecutorCreate builds a hook executor request that creates one
// row of model. It is called by HookCreateRow; applications do not call it
// directly.
func RuntimeHookExecutorCreate(model ModelID, input FrozenMutationInput) RuntimeHookExecutorRequest {
	copy := cloneFrozenMutationInput(input)
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorCreateOperation, model: model, input: &copy}
}

// RuntimeHookExecutorUpdate builds a hook executor request that updates the
// row selected by target. It is called by HookUpdateRow; applications do not
// call it directly.
func RuntimeHookExecutorUpdate(model ModelID, target FrozenMutationTarget, input FrozenMutationInput) RuntimeHookExecutorRequest {
	targetCopy, inputCopy := cloneFrozenMutationTarget(target), cloneFrozenMutationInput(input)
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorUpdateOperation, model: model, input: &inputCopy, target: &targetCopy}
}

// RuntimeHookExecutorDelete builds a hook executor request that deletes the
// row selected by target. It is called by HookDeleteRow; applications do not
// call it directly.
func RuntimeHookExecutorDelete(model ModelID, target FrozenMutationTarget) RuntimeHookExecutorRequest {
	copy := cloneFrozenMutationTarget(target)
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorDeleteOperation, model: model, target: &copy}
}

// RuntimeHookExecutorUpsert builds a hook executor request that updates the
// row selected by target or creates it. It is called by HookUpsertRow;
// applications do not call it directly.
func RuntimeHookExecutorUpsert(model ModelID, target FrozenMutationTarget, create, update FrozenMutationInput) RuntimeHookExecutorRequest {
	targetCopy, createCopy, updateCopy := cloneFrozenMutationTarget(target), cloneFrozenMutationInput(create), cloneFrozenMutationInput(update)
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorUpsertOperation, model: model, target: &targetCopy, input: &createCopy, update: &updateCopy}
}

// RuntimeHookExecutorUpdateMany builds a hook executor request that updates
// every row matching predicate. It is called by HookUpdateManyRows;
// applications do not call it directly.
func RuntimeHookExecutorUpdateMany(model ModelID, predicate FrozenPredicate, input FrozenMutationInput) RuntimeHookExecutorRequest {
	predicateCopy, inputCopy := cloneFrozenPredicate(predicate), cloneFrozenMutationInput(input)
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorUpdateManyOperation, model: model, predicate: &predicateCopy, input: &inputCopy}
}

// RuntimeHookExecutorDeleteMany builds a hook executor request that deletes
// every row matching predicate. It is called by HookDeleteManyRows;
// applications do not call it directly.
func RuntimeHookExecutorDeleteMany(model ModelID, predicate FrozenPredicate) RuntimeHookExecutorRequest {
	copy := cloneFrozenPredicate(predicate)
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorDeleteManyOperation, model: model, predicate: &copy}
}

// RuntimeHookExecutorEnqueue builds a hook executor request that enqueues
// pending. It is called by HookEnqueue; applications do not call it directly.
func RuntimeHookExecutorEnqueue(pending queue.Pending) RuntimeHookExecutorRequest {
	return RuntimeHookExecutorRequest{operation: RuntimeHookExecutorEnqueueOperation, pending: &pending}
}

// Operation returns the requested operation.
func (request RuntimeHookExecutorRequest) Operation() RuntimeHookExecutorOperation {
	return request.operation
}

// ModelID returns the model the request reads or writes, or the zero ID for an
// enqueue request.
func (request RuntimeHookExecutorRequest) ModelID() ModelID { return request.model }

// Read returns the find-many request, and false for other operations.
func (request RuntimeHookExecutorRequest) Read() (FrozenReadRequest, bool) {
	if request.read == nil {
		return FrozenReadRequest{}, false
	}
	return *request.read, true
}

// Input returns a copy of the create, update, or update-many input (the create
// input for an upsert), and false when the operation has none.
func (request RuntimeHookExecutorRequest) Input() (FrozenMutationInput, bool) {
	if request.input == nil {
		return FrozenMutationInput{}, false
	}
	return cloneFrozenMutationInput(*request.input), true
}

// UpdateInput returns a copy of an upsert's update input, and false for other
// operations.
func (request RuntimeHookExecutorRequest) UpdateInput() (FrozenMutationInput, bool) {
	if request.update == nil {
		return FrozenMutationInput{}, false
	}
	return cloneFrozenMutationInput(*request.update), true
}

// Target returns a copy of the row target of an update, delete, or upsert, and
// false for other operations.
func (request RuntimeHookExecutorRequest) Target() (FrozenMutationTarget, bool) {
	if request.target == nil {
		return FrozenMutationTarget{}, false
	}
	return cloneFrozenMutationTarget(*request.target), true
}

// Predicate returns a copy of the filter of an update-many or delete-many, and
// false for other operations.
func (request RuntimeHookExecutorRequest) Predicate() (FrozenPredicate, bool) {
	if request.predicate == nil {
		return FrozenPredicate{}, false
	}
	return cloneFrozenPredicate(*request.predicate), true
}

// Pending returns the job of an enqueue request, and false for other
// operations.
func (request RuntimeHookExecutorRequest) Pending() (queue.Pending, bool) {
	if request.pending == nil {
		return queue.Pending{}, false
	}
	return *request.pending, true
}

// RuntimeHookExecutorResult is the model-erased result of one hook executor
// request: rows, an affected row count, or an enqueued job ID.
// It is used by the golem runtime; applications do not use it directly.
type RuntimeHookExecutorResult struct {
	rows  []RuntimeModelRow
	count int64
	job   queue.JobID
}

// RuntimeHookExecutorRows builds a result carrying copies of rows.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeHookExecutorRows(rows ...RuntimeModelRow) RuntimeHookExecutorResult {
	return RuntimeHookExecutorResult{rows: cloneRuntimeModelRows(rows)}
}

// RuntimeHookExecutorCount builds a result carrying an affected row count.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeHookExecutorCount(count int64) RuntimeHookExecutorResult {
	return RuntimeHookExecutorResult{count: count}
}

// RuntimeHookExecutorJob builds a result carrying an enqueued job's ID.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeHookExecutorJob(id queue.JobID) RuntimeHookExecutorResult {
	return RuntimeHookExecutorResult{job: id}
}

// JobID returns the enqueued job's ID, or the empty ID for other results.
func (result RuntimeHookExecutorResult) JobID() queue.JobID { return result.job }

// Rows returns copies of the result rows.
func (result RuntimeHookExecutorResult) Rows() []RuntimeModelRow {
	return cloneRuntimeModelRows(result.rows)
}

// Count returns the affected row count.
func (result RuntimeHookExecutorResult) Count() int64 { return result.count }

func runHookExecutor(ctx context.Context, executor HookExecutor, request RuntimeHookExecutorRequest) (RuntimeHookExecutorResult, error) {
	if ctx == nil || executor.execute == nil {
		return RuntimeHookExecutorResult{}, fmt.Errorf("hook executor is unavailable outside a transaction-after hook")
	}
	return executor.execute(ctx, request)
}

// HookEnqueue enqueues pending on the transaction of the transaction-after
// hook that received executor, in its own savepoint, so the job exists only if
// the write commits. It returns the new job's ID, or the ID of an active job
// whose queue.Dedupe key matches. It fails when executor is used outside its
// hook, and with queue.CodeConfigInvalid when the application has no
// Config.Queue; a hook may handle the error and let the write commit without
// the job.
func HookEnqueue(ctx context.Context, executor HookExecutor, pending queue.Pending) (queue.JobID, error) {
	result, err := runHookExecutor(ctx, executor, RuntimeHookExecutorEnqueue(pending))
	if err != nil {
		return "", err
	}
	return result.JobID(), nil
}

// HookFindManyRows reads the rows of descriptor's model that options select,
// on the transaction of the transaction-after hook that received executor and
// as that hook's caller. It fails when options are invalid, when executor is
// used outside its hook, or when the read fails.
func HookFindManyRows[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], options ...ReadOption[M]) ([]Row[M], error) {
	frozen, err := FreezeFindMany(descriptor, options...)
	if err != nil {
		return nil, err
	}
	result, err := runHookExecutor(ctx, executor, RuntimeHookExecutorFindMany(frozen))
	if err != nil {
		return nil, err
	}
	runtimeRows := result.Rows()
	rows := make([]Row[M], len(runtimeRows))
	for index := range runtimeRows {
		rows[index], err = RuntimeTypedReadRow(descriptor, runtimeRows[index])
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// HookCreateRow creates one row of descriptor's model from input on the
// transaction of the transaction-after hook that received executor, in its own
// savepoint, and returns the created row. It fails with CodeBadUserInput when
// input is invalid, when executor is used outside its hook, or when the write
// fails.
func HookCreateRow[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], input CreateInput[M]) (Row[M], error) {
	frozen, err := RuntimeFreezeCreateInput(input)
	if err != nil {
		return Row[M]{}, err
	}
	return runHookMutationRow(ctx, executor, descriptor, RuntimeHookExecutorCreate(descriptor.Metadata().ModelID(), frozen))
}

// HookUpdateRow updates the row selected by target with input on the
// transaction of the transaction-after hook that received executor, in its own
// savepoint, and returns the updated row. It fails with CodeBadUserInput when
// target or input is invalid, when executor is used outside its hook, or when
// the write fails.
func HookUpdateRow[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], target MutationTarget[M], input UpdateInput[M]) (Row[M], error) {
	frozenTarget, err := RuntimeFreezeMutationTarget(target)
	if err != nil {
		return Row[M]{}, err
	}
	frozenInput, err := RuntimeFreezeUpdateInput(input)
	if err != nil {
		return Row[M]{}, err
	}
	return runHookMutationRow(ctx, executor, descriptor, RuntimeHookExecutorUpdate(descriptor.Metadata().ModelID(), frozenTarget, frozenInput))
}

// HookDeleteRow deletes the row selected by target on the transaction of the
// transaction-after hook that received executor, in its own savepoint, and
// returns the deleted row. It fails with CodeBadUserInput when target is
// invalid, when executor is used outside its hook, or when the write fails.
func HookDeleteRow[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], target MutationTarget[M]) (Row[M], error) {
	frozen, err := RuntimeFreezeMutationTarget(target)
	if err != nil {
		return Row[M]{}, err
	}
	return runHookMutationRow(ctx, executor, descriptor, RuntimeHookExecutorDelete(descriptor.Metadata().ModelID(), frozen))
}

// HookUpsertRow updates the row selected by target with update, or creates it
// from create when it does not exist, on the transaction of the
// transaction-after hook that received executor, in its own savepoint, and
// returns the resulting row. It fails with CodeBadUserInput when target or an
// input is invalid, when executor is used outside its hook, or when the write
// fails.
func HookUpsertRow[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], target MutationTarget[M], create CreateInput[M], update UpdateInput[M]) (Row[M], error) {
	frozenTarget, err := RuntimeFreezeMutationTarget(target)
	if err != nil {
		return Row[M]{}, err
	}
	frozenCreate, err := RuntimeFreezeCreateInput(create)
	if err != nil {
		return Row[M]{}, err
	}
	frozenUpdate, err := RuntimeFreezeUpdateInput(update)
	if err != nil {
		return Row[M]{}, err
	}
	return runHookMutationRow(ctx, executor, descriptor, RuntimeHookExecutorUpsert(descriptor.Metadata().ModelID(), frozenTarget, frozenCreate, frozenUpdate))
}

// HookUpdateManyRows updates every row matching where with input on the
// transaction of the transaction-after hook that received executor, in its own
// savepoint, and returns the number of rows updated. It fails when where or
// input is invalid, when executor is used outside its hook, or when the write
// fails.
func HookUpdateManyRows[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], where Predicate[M], input UpdateManyInput[M]) (int64, error) {
	predicate, err := where.Freeze(descriptor)
	if err != nil {
		return 0, err
	}
	frozen, err := RuntimeFreezeUpdateManyInput(input)
	if err != nil {
		return 0, err
	}
	result, err := runHookExecutor(ctx, executor, RuntimeHookExecutorUpdateMany(descriptor.Metadata().ModelID(), predicate, frozen))
	return result.Count(), err
}

// HookDeleteManyRows deletes every row matching where on the transaction of
// the transaction-after hook that received executor, in its own savepoint, and
// returns the number of rows deleted. It fails when where is invalid, when
// executor is used outside its hook, or when the write fails.
func HookDeleteManyRows[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], where Predicate[M]) (int64, error) {
	predicate, err := where.Freeze(descriptor)
	if err != nil {
		return 0, err
	}
	result, err := runHookExecutor(ctx, executor, RuntimeHookExecutorDeleteMany(descriptor.Metadata().ModelID(), predicate))
	return result.Count(), err
}

func runHookMutationRow[M any](ctx context.Context, executor HookExecutor, descriptor ModelDescriptor[M], request RuntimeHookExecutorRequest) (Row[M], error) {
	result, err := runHookExecutor(ctx, executor, request)
	if err != nil {
		return Row[M]{}, err
	}
	rows := result.Rows()
	if len(rows) != 1 {
		return Row[M]{}, fmt.Errorf("hook mutation returned %d rows", len(rows))
	}
	return RuntimeTypedReadRow(descriptor, rows[0])
}
