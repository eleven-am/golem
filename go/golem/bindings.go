package golem

import (
	"bytes"
	"context"
	"fmt"
	"slices"
)

type actorContextKey struct{}

// ActorFrom is the typed context access point used by hook and custom
// operation source. A value is present only while a caller-bound hook or
// custom operation is executing; system reads bypass hooks and never install
// an actor.
func ActorFrom[A any](ctx context.Context) A {
	if ctx != nil {
		if actor, ok := ctx.Value(actorContextKey{}).(A); ok {
			return actor
		}
	}
	var actor A
	return actor
}

// RuntimeContextWithActor is the narrow runtime bridge used immediately around
// generated hook invocation.
func RuntimeContextWithActor[A any](ctx context.Context, actor A) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, actorContextKey{}, actor)
}

// FindOneHookRequest is the request a Before hook for findOne receives. The
// hook may change the selector and options; the caller's read policy is applied
// after it and cannot be removed. Generated code exposes it per model as
// <Model>FindOneRequest.
type FindOneHookRequest[M any] struct {
	selector UniqueSelectorValue[M]
	options  []ReadOption[M]
}

// FindOneHookResult is the result an After hook for findOne receives.
// Generated code exposes it per model as <Model>FindOneResult.
type FindOneHookResult[M any] struct{ row Row[M] }

// FindFirstHookRequest is the request a Before hook for findFirst receives.
// The hook may change the options; the caller's read policy is applied after
// it. Generated code exposes it per model as <Model>FindFirstRequest.
type FindFirstHookRequest[M any] struct{ options []ReadOption[M] }

// FindFirstHookResult is the result an After hook for findFirst receives.
// Generated code exposes it per model as <Model>FindFirstResult.
type FindFirstHookResult[M any] struct {
	row   Row[M]
	found bool
}

// FindManyHookRequest is the request a Before hook for findMany receives. The
// hook may change the options; the caller's read policy is applied after it.
// Generated code exposes it per model as <Model>FindManyRequest.
type FindManyHookRequest[M any] struct{ options []ReadOption[M] }

// FindManyHookResult is the result an After hook for findMany receives.
// Generated code exposes it per model as <Model>FindManyResult.
type FindManyHookResult[M any] struct{ rows []Row[M] }

// CreateHookRequest is the request a Before hook for create receives. Change
// it with SetCreate or ReplaceInput. Generated code exposes it per model as
// <Model>CreateRequest.
type CreateHookRequest[M any] struct{ input CreateInput[M] }

// CreateHookResult is the result After and AfterCommit hooks for create
// receive. Generated code exposes it per model as <Model>CreateResult.
type CreateHookResult[M any] struct {
	row      Row[M]
	executor HookExecutor
}

// UpdateHookRequest is the request a Before hook for update receives.
// Generated code exposes it per model as <Model>UpdateRequest.
type UpdateHookRequest[M any] struct {
	target       mutationTargetNode[M]
	frozenTarget *FrozenMutationTarget
	input        UpdateInput[M]
}

// UpdateHookResult is the result After and AfterCommit hooks for update
// receive. Generated code exposes it per model as <Model>UpdateResult.
type UpdateHookResult[M any] struct {
	before   Row[M]
	after    Row[M]
	executor HookExecutor
}

// DeleteHookRequest is the request a Before hook for delete receives.
// Generated code exposes it per model as <Model>DeleteRequest.
type DeleteHookRequest[M any] struct {
	target       mutationTargetNode[M]
	frozenTarget *FrozenMutationTarget
}

// DeleteHookResult is the result After and AfterCommit hooks for delete
// receive. Generated code exposes it per model as <Model>DeleteResult.
type DeleteHookResult[M any] struct {
	before   Row[M]
	executor HookExecutor
}

// UpdateManyHookRequest is the request a Before hook for updateMany receives.
// Generated code exposes it per model as <Model>UpdateManyRequest.
type UpdateManyHookRequest[M any] struct {
	where Predicate[M]
	input UpdateManyInput[M]
}

// UpdateManyHookResult is the result After and AfterCommit hooks for
// updateMany receive. Generated code exposes it per model as
// <Model>UpdateManyResult.
type UpdateManyHookResult[M any] struct {
	count    int64
	executor HookExecutor
}

// DeleteManyHookRequest is the request a Before hook for deleteMany receives.
// Generated code exposes it per model as <Model>DeleteManyRequest.
type DeleteManyHookRequest[M any] struct{ where Predicate[M] }

// DeleteManyHookResult is the result After and AfterCommit hooks for
// deleteMany receive. Generated code exposes it per model as
// <Model>DeleteManyResult.
type DeleteManyHookResult[M any] struct {
	count    int64
	executor HookExecutor
}

// RuntimeFindOneHookRequest builds a findOne hook request from copies of
// selector and options. It is called by the golem runtime; applications do not
// call it directly.
func RuntimeFindOneHookRequest[M any](selector UniqueSelectorValue[M], options []ReadOption[M]) *FindOneHookRequest[M] {
	return &FindOneHookRequest[M]{selector: cloneUniqueSelectorValue(selector), options: cloneReadOptions(options)}
}

// RuntimeFindFirstHookRequest builds a findFirst hook request from copies of
// options. It is called by the golem runtime; applications do not call it
// directly.
func RuntimeFindFirstHookRequest[M any](options []ReadOption[M]) *FindFirstHookRequest[M] {
	return &FindFirstHookRequest[M]{options: cloneReadOptions(options)}
}

// RuntimeFindManyHookRequest builds a findMany hook request from copies of
// options. It is called by the golem runtime; applications do not call it
// directly.
func RuntimeFindManyHookRequest[M any](options []ReadOption[M]) *FindManyHookRequest[M] {
	return &FindManyHookRequest[M]{options: cloneReadOptions(options)}
}

// Selector returns a copy of the unique selector. A nil request returns the
// zero selector.
func (request *FindOneHookRequest[M]) Selector() UniqueSelectorValue[M] {
	if request == nil {
		return UniqueSelectorValue[M]{}
	}
	return cloneUniqueSelectorValue(request.selector)
}

// Options returns copies of the read options. A nil request returns nil.
func (request *FindOneHookRequest[M]) Options() []ReadOption[M] {
	if request == nil {
		return nil
	}
	return cloneReadOptions(request.options)
}

// Options returns copies of the read options. A nil request returns nil.
func (request *FindFirstHookRequest[M]) Options() []ReadOption[M] {
	if request == nil {
		return nil
	}
	return cloneReadOptions(request.options)
}

// Options returns copies of the read options. A nil request returns nil.
func (request *FindManyHookRequest[M]) Options() []ReadOption[M] {
	if request == nil {
		return nil
	}
	return cloneReadOptions(request.options)
}

// ReplaceOptions replaces the read options with copies of options. It does
// nothing on a nil request.
func (request *FindOneHookRequest[M]) ReplaceOptions(options ...ReadOption[M]) {
	if request != nil {
		request.options = cloneReadOptions(options)
	}
}

// ReplaceSelector replaces the unique selector with a copy of selector. It
// does nothing on a nil request.
func (request *FindOneHookRequest[M]) ReplaceSelector(selector UniqueSelectorValue[M]) {
	if request != nil {
		request.selector = cloneUniqueSelectorValue(selector)
	}
}

// ReplaceOptions replaces the read options with copies of options. It does
// nothing on a nil request.
func (request *FindFirstHookRequest[M]) ReplaceOptions(options ...ReadOption[M]) {
	if request != nil {
		request.options = cloneReadOptions(options)
	}
}

// ReplaceOptions replaces the read options with copies of options. It does
// nothing on a nil request.
func (request *FindManyHookRequest[M]) ReplaceOptions(options ...ReadOption[M]) {
	if request != nil {
		request.options = cloneReadOptions(options)
	}
}

// AppendOptions adds copies of options after the existing read options. Each
// option kind may still appear only once in the read. It does nothing on a nil
// request.
func (request *FindOneHookRequest[M]) AppendOptions(options ...ReadOption[M]) {
	if request != nil {
		request.options = append(request.options, cloneReadOptions(options)...)
	}
}

// AppendOptions adds copies of options after the existing read options. Each
// option kind may still appear only once in the read. It does nothing on a nil
// request.
func (request *FindFirstHookRequest[M]) AppendOptions(options ...ReadOption[M]) {
	if request != nil {
		request.options = append(request.options, cloneReadOptions(options)...)
	}
}

// AppendOptions adds copies of options after the existing read options. Each
// option kind may still appear only once in the read. It does nothing on a nil
// request.
func (request *FindManyHookRequest[M]) AppendOptions(options ...ReadOption[M]) {
	if request != nil {
		request.options = append(request.options, cloneReadOptions(options)...)
	}
}

// RuntimeFindOneHookResult builds a findOne hook result from a copy of row. It
// is called by the golem runtime; applications do not call it directly.
func RuntimeFindOneHookResult[M any](row Row[M]) FindOneHookResult[M] {
	return FindOneHookResult[M]{row: cloneRow(row)}
}

// RuntimeFindFirstHookResult builds a findFirst hook result; row is kept only
// when found is true. It is called by the golem runtime; applications do not
// call it directly.
func RuntimeFindFirstHookResult[M any](row Row[M], found bool) FindFirstHookResult[M] {
	result := FindFirstHookResult[M]{found: found}
	if found {
		result.row = cloneRow(row)
	}
	return result
}

// RuntimeFindManyHookResult builds a findMany hook result from copies of rows.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeFindManyHookResult[M any](rows []Row[M]) FindManyHookResult[M] {
	return FindManyHookResult[M]{rows: cloneRows(rows)}
}

// Row returns a copy of the row read.
func (result FindOneHookResult[M]) Row() Row[M] { return cloneRow(result.row) }

// Row returns a copy of the row found and true, or false when no row was
// found.
func (result FindFirstHookResult[M]) Row() (Row[M], bool) {
	if !result.found {
		return Row[M]{}, false
	}
	return cloneRow(result.row), true
}

// Rows returns copies of the rows read.
func (result FindManyHookResult[M]) Rows() []Row[M] { return cloneRows(result.rows) }

func cloneReadOptions[M any](options []ReadOption[M]) []ReadOption[M] {
	result := make([]ReadOption[M], len(options))
	var witness M
	for index, option := range options {
		if option != nil {
			result[index] = readOptionValue[M]{node: cloneReadOption(option.readOption(witness))}
		}
	}
	return result
}
func cloneUniqueSelectorValue[M any](selector UniqueSelectorValue[M]) UniqueSelectorValue[M] {
	return GeneratedUniqueSelectorValue[M](selector.model, selector.key, selector.components...)
}
func cloneRows[M any](rows []Row[M]) []Row[M] {
	result := make([]Row[M], len(rows))
	for index, row := range rows {
		result[index] = cloneRow(row)
	}
	return result
}

// RuntimeCreateHookRequest builds a create hook request from a copy of input.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeCreateHookRequest[M any](input CreateInput[M]) *CreateHookRequest[M] {
	return &CreateHookRequest[M]{input: cloneCreateInput(input)}
}

// RuntimeUpdateHookRequest builds an update hook request from copies of target
// and input. It is called by the golem runtime; applications do not call it
// directly.
func RuntimeUpdateHookRequest[M any](target MutationTarget[M], input UpdateInput[M]) *UpdateHookRequest[M] {
	if frozen, err := RuntimeFreezeMutationTarget(target); err == nil {
		return &UpdateHookRequest[M]{frozenTarget: &frozen, input: cloneUpdateInput(input)}
	}
	var node mutationTargetNode[M]
	if target != nil {
		var witness M
		node = target.mutationTarget(witness)
	}
	return &UpdateHookRequest[M]{target: cloneMutationTargetNode(node), input: cloneUpdateInput(input)}
}

// RuntimeDeleteHookRequest builds a delete hook request from a copy of target.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeDeleteHookRequest[M any](target MutationTarget[M]) *DeleteHookRequest[M] {
	if frozen, err := RuntimeFreezeMutationTarget(target); err == nil {
		return &DeleteHookRequest[M]{frozenTarget: &frozen}
	}
	var node mutationTargetNode[M]
	if target != nil {
		var witness M
		node = target.mutationTarget(witness)
	}
	return &DeleteHookRequest[M]{target: cloneMutationTargetNode(node)}
}

// RuntimeUpdateManyHookRequest builds an updateMany hook request from where
// and a copy of input. It is called by the golem runtime; applications do not
// call it directly.
func RuntimeUpdateManyHookRequest[M any](where Predicate[M], input UpdateManyInput[M]) *UpdateManyHookRequest[M] {
	return &UpdateManyHookRequest[M]{where: where, input: cloneUpdateManyInput(input)}
}

// RuntimeDeleteManyHookRequest builds a deleteMany hook request from where. It
// is called by the golem runtime; applications do not call it directly.
func RuntimeDeleteManyHookRequest[M any](where Predicate[M]) *DeleteManyHookRequest[M] {
	return &DeleteManyHookRequest[M]{where: where}
}

// Input returns a copy of the create input. A nil request returns the zero
// input.
func (request *CreateHookRequest[M]) Input() CreateInput[M] {
	if request == nil {
		return CreateInput[M]{}
	}
	return cloneCreateInput(request.input)
}

// Target returns the unique target of the update. A nil request returns nil.
func (request *UpdateHookRequest[M]) Target() MutationTarget[M] {
	if request == nil {
		return nil
	}
	if request.frozenTarget != nil {
		return runtimeFrozenMutationTarget[M]{target: cloneFrozenMutationTarget(*request.frozenTarget)}
	}
	return mutationTargetFromNode(request.target)
}

// Input returns a copy of the update input. A nil request returns the zero
// input.
func (request *UpdateHookRequest[M]) Input() UpdateInput[M] {
	if request == nil {
		return UpdateInput[M]{}
	}
	return cloneUpdateInput(request.input)
}

// Target returns the unique target of the delete. A nil request returns nil.
func (request *DeleteHookRequest[M]) Target() MutationTarget[M] {
	if request == nil {
		return nil
	}
	if request.frozenTarget != nil {
		return runtimeFrozenMutationTarget[M]{target: cloneFrozenMutationTarget(*request.frozenTarget)}
	}
	return mutationTargetFromNode(request.target)
}

// Where returns the filter that selects the rows to update. A nil request
// returns the zero predicate.
func (request *UpdateManyHookRequest[M]) Where() Predicate[M] {
	if request == nil {
		return Predicate[M]{}
	}
	return request.where
}

// Input returns a copy of the update input. A nil request returns the zero
// input.
func (request *UpdateManyHookRequest[M]) Input() UpdateManyInput[M] {
	if request == nil {
		return UpdateManyInput[M]{}
	}
	return cloneUpdateManyInput(request.input)
}

// Where returns the filter that selects the rows to delete. A nil request
// returns the zero predicate.
func (request *DeleteManyHookRequest[M]) Where() Predicate[M] {
	if request == nil {
		return Predicate[M]{}
	}
	return request.where
}

// ReplaceInput replaces the create input with a copy of input. It does nothing
// on a nil request.
func (request *CreateHookRequest[M]) ReplaceInput(input CreateInput[M]) {
	if request != nil {
		request.input = cloneCreateInput(input)
	}
}

// ReplaceInput replaces the update input with a copy of input. It does nothing
// on a nil request.
func (request *UpdateHookRequest[M]) ReplaceInput(input UpdateInput[M]) {
	if request != nil {
		request.input = cloneUpdateInput(input)
	}
}

// ReplaceTarget replaces the update target with a copy of target; a nil target
// clears it. It does nothing on a nil request.
func (request *UpdateHookRequest[M]) ReplaceTarget(target MutationTarget[M]) {
	if request == nil {
		return
	}
	if target == nil {
		request.target = mutationTargetNode[M]{}
		request.frozenTarget = nil
		return
	}
	if frozen, err := RuntimeFreezeMutationTarget(target); err == nil {
		request.frozenTarget = &frozen
		request.target = mutationTargetNode[M]{}
		return
	}
	request.frozenTarget = nil
	var witness M
	request.target = cloneMutationTargetNode(target.mutationTarget(witness))
}

// ReplaceTarget replaces the delete target with a copy of target; a nil target
// clears it. It does nothing on a nil request.
func (request *DeleteHookRequest[M]) ReplaceTarget(target MutationTarget[M]) {
	if request == nil {
		return
	}
	if target == nil {
		request.target = mutationTargetNode[M]{}
		request.frozenTarget = nil
		return
	}
	if frozen, err := RuntimeFreezeMutationTarget(target); err == nil {
		request.frozenTarget = &frozen
		request.target = mutationTargetNode[M]{}
		return
	}
	request.frozenTarget = nil
	var witness M
	request.target = cloneMutationTargetNode(target.mutationTarget(witness))
}

// ReplaceInput replaces the update input with a copy of input. It does nothing
// on a nil request.
func (request *UpdateManyHookRequest[M]) ReplaceInput(input UpdateManyInput[M]) {
	if request != nil {
		request.input = cloneUpdateManyInput(input)
	}
}

// ReplaceWhere replaces the filter that selects the rows to update. It does
// nothing on a nil request.
func (request *UpdateManyHookRequest[M]) ReplaceWhere(where Predicate[M]) {
	if request != nil {
		request.where = where
	}
}

// ReplaceWhere replaces the filter that selects the rows to delete. It does
// nothing on a nil request.
func (request *DeleteManyHookRequest[M]) ReplaceWhere(where Predicate[M]) {
	if request != nil {
		request.where = where
	}
}

// SetCreate preserves model and value type identity at compile time and
// replaces the field's prior create assignment in the owned hook facade. The
// mutation binder still verifies generated identity and write exposure afterward.
func SetCreate[M, V any](request *CreateHookRequest[M], field CreateFieldCapability[M, V], value V) error {
	if request == nil || field == nil {
		return invalidMutation("create", ModelID{}, FieldID{}, "create hook request or field is invalid")
	}
	var modelWitness M
	var valueWitness V
	model, column := field.generatedCreateFieldCapability(modelWitness, valueWitness)
	if column == nil {
		return invalidMutation("create", request.input.model, FieldID{}, "create hook request or field is invalid")
	}
	if request.input.model == (ModelID{}) && model == (ModelID{}) && column.fieldIdentity() == (FieldID{}) {
		// Preserve the P1 signature-probe behavior. Runtime-created P4 hook
		// requests always carry a non-zero model identity and never take this
		// compatibility-only zero-shell path.
		return nil
	}
	if request.input.model == (ModelID{}) || model != request.input.model || column.fieldIdentity() == (FieldID{}) {
		return invalidMutation("create", request.input.model, column.fieldIdentity(), "create hook request or field is invalid")
	}
	var witness M
	node := GeneratedCreateFieldValue(request.input.model, column, value).createMutationValue(witness)
	values := make([]mutationValueNode, 0, len(request.input.values)+1)
	replaced := false
	for _, existing := range request.input.values {
		if existing.field == node.field {
			if !replaced {
				values = append(values, node.clone())
				replaced = true
			}
			continue
		}
		values = append(values, existing.clone())
	}
	if !replaced {
		values = append(values, node.clone())
	}
	request.input.values = values
	return nil
}

// RuntimeUpdateManyHookResult builds an updateMany hook result that reports
// count rows and has no executor. It is part of the runtime bridge;
// applications do not call it directly.
func RuntimeUpdateManyHookResult[M any](count int64) UpdateManyHookResult[M] {
	return UpdateManyHookResult[M]{count: count}
}

// RuntimeDeleteManyHookResult builds a deleteMany hook result that reports
// count rows and has no executor. It is part of the runtime bridge;
// applications do not call it directly.
func RuntimeDeleteManyHookResult[M any](count int64) DeleteManyHookResult[M] {
	return DeleteManyHookResult[M]{count: count}
}

func runtimeCreateHookResultWithExecutor[M any](row Row[M], executor HookExecutor) CreateHookResult[M] {
	return CreateHookResult[M]{row: cloneRow(row), executor: executor}
}
func runtimeUpdateHookResultWithExecutor[M any](before, after Row[M], executor HookExecutor) UpdateHookResult[M] {
	return UpdateHookResult[M]{before: cloneRow(before), after: cloneRow(after), executor: executor}
}
func runtimeDeleteHookResultWithExecutor[M any](before Row[M], executor HookExecutor) DeleteHookResult[M] {
	return DeleteHookResult[M]{before: cloneRow(before), executor: executor}
}
func runtimeUpdateManyHookResultWithExecutor[M any](count int64, executor HookExecutor) UpdateManyHookResult[M] {
	return UpdateManyHookResult[M]{count: count, executor: executor}
}
func runtimeDeleteManyHookResultWithExecutor[M any](count int64, executor HookExecutor) DeleteManyHookResult[M] {
	return DeleteManyHookResult[M]{count: count, executor: executor}
}

// Row returns a copy of the created row.
func (result CreateHookResult[M]) Row() Row[M] { return cloneRow(result.row) }

// Before returns a copy of the row as it was before the update.
func (result UpdateHookResult[M]) Before() Row[M] { return cloneRow(result.before) }

// After returns a copy of the row as it is after the update.
func (result UpdateHookResult[M]) After() Row[M] { return cloneRow(result.after) }

// Before returns a copy of the deleted row as it was before the delete.
func (result DeleteHookResult[M]) Before() Row[M] { return cloneRow(result.before) }

// Count returns the number of rows updated.
func (result UpdateManyHookResult[M]) Count() int64 { return result.count }

// Count returns the number of rows deleted.
func (result DeleteManyHookResult[M]) Count() int64 { return result.count }

// Executor returns the capability for Golem operations on the hook's
// transaction, used with HookFindManyRows, HookCreateRow and the other
// Hook*Row helpers and with HookEnqueue. It works only while an After hook
// runs, and is the zero HookExecutor in an AfterCommit hook.
func (result CreateHookResult[M]) Executor() HookExecutor { return result.executor }

// Executor returns the capability for Golem operations on the hook's
// transaction, used with HookFindManyRows, HookCreateRow and the other
// Hook*Row helpers and with HookEnqueue. It works only while an After hook
// runs, and is the zero HookExecutor in an AfterCommit hook.
func (result UpdateHookResult[M]) Executor() HookExecutor { return result.executor }

// Executor returns the capability for Golem operations on the hook's
// transaction, used with HookFindManyRows, HookCreateRow and the other
// Hook*Row helpers and with HookEnqueue. It works only while an After hook
// runs, and is the zero HookExecutor in an AfterCommit hook.
func (result DeleteHookResult[M]) Executor() HookExecutor { return result.executor }

// Executor returns the capability for Golem operations on the hook's
// transaction, used with HookFindManyRows, HookCreateRow and the other
// Hook*Row helpers and with HookEnqueue. It works only while an After hook
// runs, and is the zero HookExecutor in an AfterCommit hook.
func (result UpdateManyHookResult[M]) Executor() HookExecutor { return result.executor }

// Executor returns the capability for Golem operations on the hook's
// transaction, used with HookFindManyRows, HookCreateRow and the other
// Hook*Row helpers and with HookEnqueue. It works only while an After hook
// runs, and is the zero HookExecutor in an AfterCommit hook.
func (result DeleteManyHookResult[M]) Executor() HookExecutor { return result.executor }

// AfterCommitFailure reports trusted post-commit hook failures without
// changing an already committed mutation into an operation error.
type AfterCommitFailure struct {
	operation HookOperation
	model     ModelID
	cause     error
}

// RuntimeAfterCommitFailure builds the report of an AfterCommit hook error for
// operation on model. It is called by the golem runtime; applications do not
// call it directly.
func RuntimeAfterCommitFailure(operation HookOperation, model ModelID, cause error) AfterCommitFailure {
	return AfterCommitFailure{operation: operation, model: model, cause: cause}
}

// Operation returns the operation whose AfterCommit hook failed.
func (failure AfterCommitFailure) Operation() HookOperation { return failure.operation }

// Model returns the model whose AfterCommit hook failed.
func (failure AfterCommitFailure) Model() ModelID { return failure.model }

// Cause returns the error the hook failed with.
func (failure AfterCommitFailure) Cause() error { return failure.cause }

// HookOperation names the operation a hook runs for, such as HookCreate.
type HookOperation string

// HookPhase names when a hook runs: HookBefore before the operation, HookAfter
// after it inside its transaction, and HookAfterCommit once the transaction
// has committed.
type HookPhase string

const (
	HookFindOne    HookOperation = "findOne"
	HookFindFirst  HookOperation = "findFirst"
	HookFindMany   HookOperation = "findMany"
	HookCreate     HookOperation = "create"
	HookUpdate     HookOperation = "update"
	HookDelete     HookOperation = "delete"
	HookUpdateMany HookOperation = "updateMany"
	HookDeleteMany HookOperation = "deleteMany"

	HookBefore      HookPhase = "before"
	HookAfter       HookPhase = "after"
	HookAfterCommit HookPhase = "afterCommit"
)

// PolicyFactory is called once per execution with the freshly resolved actor.
type PolicyFactory[A any] func(A) (FrozenPolicy, error)

// PolicyBinding is an immutable generated descriptor that attaches a model's
// policy factory to the application. Its fields are opaque.
type PolicyBinding[A any] struct {
	model ModelID
	build PolicyFactory[A]
}

// HookBinding is an immutable generated descriptor that attaches one hook
// method to a model, operation and phase. Its fields are opaque.
type HookBinding[A any] struct {
	model          ModelID
	operation      HookOperation
	phase          HookPhase
	invoke         func(context.Context, any) error
	readBefore     readBeforeBridge
	readResult     readResultBridge
	mutationBefore mutationBeforeBridge
	mutationResult mutationResultBridge
	_              func() A
}

// PackageBindings holds the policy and hook bindings generated for one schema
// package, stamped with the schema generation digest it was generated for.
type PackageBindings[A any] struct {
	generation SchemaDigest
	policies   []PolicyBinding[A]
	hooks      []HookBinding[A]
}

// ApplicationBindings is the complete, immutable set of generated bindings for
// an application, returned by the generated GolemGeneratedApplicationBindings
// function.
type ApplicationBindings[A any] struct {
	generation    SchemaDigest
	packages      []PackageBindings[A]
	operations    map[uintptr]generatedOperation
	pages         map[uintptr]GeneratedPageQuery
	invalidations map[invalidationBindingKey]GeneratedInvalidationBinding[A]
}

// GeneratedPolicyBinding attaches build as the policy factory of model. It is
// called by generated code; applications do not call it directly.
func GeneratedPolicyBinding[A, M any](model ModelID, build PolicyFactory[A]) PolicyBinding[A] {
	return PolicyBinding[A]{model: model, build: build}
}

// GeneratedBeforeHookBinding attaches invoke as the Before hook of operation
// on model. It is called by generated code; applications do not call it
// directly.
func GeneratedBeforeHookBinding[A, M, Request any](model ModelID, operation HookOperation, invoke func(context.Context, *Request) error) HookBinding[A] {
	return HookBinding[A]{model: model, operation: operation, phase: HookBefore, readBefore: generatedReadBeforeBridge[M](operation, invoke), mutationBefore: generatedMutationBeforeBridge[M](operation, invoke), invoke: func(ctx context.Context, value any) error {
		request, ok := value.(*Request)
		if !ok {
			return errGeneratedBindingType
		}
		return invoke(ctx, request)
	}}
}

// GeneratedAfterHookBinding attaches invoke as the After hook of operation on
// model. It is called by generated code; applications do not call it directly.
func GeneratedAfterHookBinding[A, M, Result any](model ModelID, operation HookOperation, invoke func(context.Context, Result) error) HookBinding[A] {
	return HookBinding[A]{model: model, operation: operation, phase: HookAfter, readResult: generatedReadResultBridge[M](operation, invoke), mutationResult: generatedMutationResultBridge[M](operation, invoke), invoke: func(ctx context.Context, value any) error {
		result, ok := value.(Result)
		if !ok {
			return errGeneratedBindingType
		}
		return invoke(ctx, result)
	}}
}

// GeneratedAfterCommitHookBinding attaches invoke as the AfterCommit hook of
// operation on model. It is called by generated code; applications do not call
// it directly.
func GeneratedAfterCommitHookBinding[A, M, Result any](model ModelID, operation HookOperation, invoke func(context.Context, Result) error) HookBinding[A] {
	binding := GeneratedAfterHookBinding[A, M](model, operation, invoke)
	binding.phase = HookAfterCommit
	return binding
}

// GeneratedPackageBindings builds unstamped package bindings from copies of
// policies and hooks. It is called by generated code; applications do not call
// it directly.
func GeneratedPackageBindings[A any](policies []PolicyBinding[A], hooks []HookBinding[A]) PackageBindings[A] {
	return PackageBindings[A]{policies: append([]PolicyBinding[A](nil), policies...), hooks: append([]HookBinding[A](nil), hooks...)}
}

// GeneratedStampedPackageBindings builds package bindings stamped with
// generation from copies of policies and hooks. It is called by generated
// code; applications do not call it directly.
func GeneratedStampedPackageBindings[A any](generation SchemaDigest, policies []PolicyBinding[A], hooks []HookBinding[A]) PackageBindings[A] {
	result := GeneratedPackageBindings(policies, hooks)
	result.generation = generation
	return result
}

// GenerationDigest returns the schema generation digest the package was
// stamped with, or the zero digest when it is unstamped.
func (bindings PackageBindings[A]) GenerationDigest() SchemaDigest { return bindings.generation }

// GeneratedApplicationBindings combines package bindings and checks that each
// was generated for expected, returning an error on a mismatch. It is called
// by generated code; applications do not call it directly.
func GeneratedApplicationBindings[A any](expected SchemaDigest, packages ...PackageBindings[A]) (ApplicationBindings[A], error) {
	digests := make([]SchemaDigest, len(packages))
	for index, pkg := range packages {
		digests[index] = pkg.generation
	}
	if err := validateGenerationDigests("bindings", expected, digests); err != nil {
		return ApplicationBindings[A]{}, err
	}
	return ApplicationBindings[A]{generation: expected, packages: append([]PackageBindings[A](nil), packages...)}, nil
}

// GenerationDigest returns the schema generation digest the bindings were
// built for.
func (bindings ApplicationBindings[A]) GenerationDigest() SchemaDigest { return bindings.generation }

// PolicyInventory returns the statically attached model identities without
// executing application policy code. The returned slice is detached from the
// generated binding graph.
func (bindings ApplicationBindings[A]) PolicyInventory() []ModelID {
	result := make([]ModelID, 0)
	for _, pkg := range bindings.packages {
		for _, binding := range pkg.policies {
			result = append(result, binding.model)
		}
	}
	slices.SortFunc(result, func(left, right ModelID) int { return bytes.Compare(left[:], right[:]) })
	return result
}

// RuntimeHookMetadata describes one bound hook: its model, operation and
// phase. RuntimeHookInventory returns it to the golem runtime.
type RuntimeHookMetadata struct {
	Model     ModelID
	Operation HookOperation
	Phase     HookPhase
}

func invokeGeneratedHookSafely(invoke func() error) (err error) {
	defer func() {
		if recover() != nil {
			// Panic payloads are arbitrary application data. Transactional/read
			// hooks have no trusted panic-reporting callback, so collapse them to
			// a fixed cause that the runtime wraps in its existing closed hook
			// error category.
			err = fmt.Errorf("generated hook panicked")
		}
	}()
	return invoke()
}

// RuntimeHookInventory returns the model, operation and phase of every bound
// hook, in package and declaration order. It is called by the golem runtime;
// applications do not call it directly.
func (bindings ApplicationBindings[A]) RuntimeHookInventory() []RuntimeHookMetadata {
	result := make([]RuntimeHookMetadata, 0)
	for _, pkg := range bindings.packages {
		for _, binding := range pkg.hooks {
			result = append(result, RuntimeHookMetadata{Model: binding.model, Operation: binding.operation, Phase: binding.phase})
		}
	}
	return result
}

// RuntimeInvokeHooks executes matching generated hooks in deterministic package
// and declaration order. The opaque payload type is checked by each generated
// bridge before application code runs.
func RuntimeInvokeHooks[A any](ctx context.Context, bindings ApplicationBindings[A], model ModelID, operation HookOperation, phase HookPhase, payload any) error {
	if ctx == nil || model == (ModelID{}) || payload == nil {
		return fmt.Errorf("generated hooks: context, model, and payload are required")
	}
	for packageIndex, pkg := range bindings.packages {
		if pkg.generation != bindings.generation {
			return fmt.Errorf("generated hooks: package %d generation mismatch", packageIndex)
		}
		for _, binding := range pkg.hooks {
			if binding.model != model || binding.operation != operation || binding.phase != phase {
				continue
			}
			if binding.invoke == nil {
				return fmt.Errorf("generated hooks: matching hook is incomplete")
			}
			if err := invokeGeneratedHookSafely(func() error { return binding.invoke(ctx, payload) }); err != nil {
				return err
			}
		}
	}
	return nil
}

func invokeBeforeHookBindings[A any](bindings ApplicationBindings[A], model ModelID, operation HookOperation, family string, invoke func(HookBinding[A]) error) error {
	for packageIndex, pkg := range bindings.packages {
		if pkg.generation != bindings.generation {
			return fmt.Errorf("generated %s hooks: package %d generation mismatch", family, packageIndex)
		}
		for _, binding := range pkg.hooks {
			if binding.model == model && binding.operation == operation && binding.phase == HookBefore {
				if err := invoke(binding); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// RuntimeInvokeMutationBeforeHooks runs generated hooks one at a time. The
// validator is invoked after every transformation so a later hook can never
// observe an unbound or unauthorized request produced by an earlier hook.
func RuntimeInvokeMutationBeforeHooks[A any](ctx context.Context, bindings ApplicationBindings[A], request RuntimeMutationHookRequest, validate func(RuntimeMutationHookRequest) error) (RuntimeMutationHookRequest, error) {
	if ctx == nil || request.model == (ModelID{}) || validate == nil {
		return RuntimeMutationHookRequest{}, fmt.Errorf("generated mutation hooks: context, request, and validator are required")
	}
	current := request
	err := invokeBeforeHookBindings(bindings, request.model, request.operation, "mutation", func(binding HookBinding[A]) error {
		if binding.mutationBefore == nil {
			return fmt.Errorf("generated mutation hooks: matching before hook has no mutation bridge")
		}
		if err := invokeGeneratedHookSafely(func() error {
			var invokeErr error
			current, invokeErr = binding.mutationBefore(ctx, current)
			return invokeErr
		}); err != nil {
			return err
		}
		return validate(current)
	})
	if err != nil {
		return RuntimeMutationHookRequest{}, err
	}
	return current, nil
}

// RuntimeInvokeMutationResultHooks runs the hooks of phase, which must be
// HookAfter or HookAfterCommit, bound to the result's model and operation.
// They run in package and declaration order and stop at the first error; a
// panicking hook becomes an error. It is called by the golem runtime;
// applications do not call it directly.
func RuntimeInvokeMutationResultHooks[A any](ctx context.Context, bindings ApplicationBindings[A], result RuntimeMutationHookResult, phase HookPhase) error {
	if ctx == nil || result.model == (ModelID{}) || (phase != HookAfter && phase != HookAfterCommit) {
		return fmt.Errorf("generated mutation hooks: invalid result invocation")
	}
	for packageIndex, pkg := range bindings.packages {
		if pkg.generation != bindings.generation {
			return fmt.Errorf("generated mutation hooks: package %d generation mismatch", packageIndex)
		}
		for _, binding := range pkg.hooks {
			if binding.model != result.model || binding.operation != result.operation || binding.phase != phase {
				continue
			}
			if binding.mutationResult == nil {
				return fmt.Errorf("generated mutation hooks: matching result hook has no mutation bridge")
			}
			if err := invokeGeneratedHookSafely(func() error { return binding.mutationResult(ctx, result) }); err != nil {
				return err
			}
		}
	}
	return nil
}

// RuntimeInvokeReadBeforeHooks restores the generated concrete model type for
// each matching hook, then freezes and validates every transformation before a
// later hook may observe it. No SQL is performed by this boundary.
func RuntimeInvokeReadBeforeHooks[A any](ctx context.Context, bindings ApplicationBindings[A], request RuntimeReadHookRequest, validate func(RuntimeReadHookRequest) error) (RuntimeReadHookRequest, error) {
	if ctx == nil || request.model == (ModelID{}) || validate == nil {
		return RuntimeReadHookRequest{}, fmt.Errorf("generated read hooks: context, request, and validator are required")
	}
	current := request
	err := invokeBeforeHookBindings(bindings, request.model, request.operation, "read", func(binding HookBinding[A]) error {
		if binding.readBefore == nil {
			return fmt.Errorf("generated read hooks: matching before hook has no read bridge")
		}
		if err := invokeGeneratedHookSafely(func() error {
			var invokeErr error
			current, invokeErr = binding.readBefore(ctx, current)
			return invokeErr
		}); err != nil {
			return err
		}
		return validate(current)
	})
	if err != nil {
		return RuntimeReadHookRequest{}, err
	}
	return current, nil
}

// RuntimeInvokeReadResultHooks runs the After hooks bound to the result's
// model and read operation. They run in package and declaration order and stop
// at the first error; a panicking hook becomes an error. It is called by the
// golem runtime; applications do not call it directly.
func RuntimeInvokeReadResultHooks[A any](ctx context.Context, bindings ApplicationBindings[A], result RuntimeReadHookResult) error {
	if ctx == nil || result.model == (ModelID{}) {
		return fmt.Errorf("generated read hooks: invalid result invocation")
	}
	for packageIndex, pkg := range bindings.packages {
		if pkg.generation != bindings.generation {
			return fmt.Errorf("generated read hooks: package %d generation mismatch", packageIndex)
		}
		for _, binding := range pkg.hooks {
			if binding.model != result.model || binding.operation != result.operation || binding.phase != HookAfter {
				continue
			}
			if binding.readResult == nil {
				return fmt.Errorf("generated read hooks: matching result hook has no read bridge")
			}
			if err := invokeGeneratedHookSafely(func() error { return binding.readResult(ctx, result) }); err != nil {
				return err
			}
		}
	}
	return nil
}

// GeneratedPolicySet is one actor-specific, execution-scoped factory result.
// It is immutable and intentionally carries no actor value.
type GeneratedPolicySet struct {
	generation SchemaDigest
	policies   []FrozenPolicy
	operations map[OperationID][]FrozenPolicy
}

// GenerationDigest returns the schema generation digest of the bindings the
// set was built from.
func (set GeneratedPolicySet) GenerationDigest() SchemaDigest { return set.generation }

// Policies returns copies of the frozen model policies, in binding order.
func (set GeneratedPolicySet) Policies() []FrozenPolicy {
	result := make([]FrozenPolicy, len(set.policies))
	for index, policy := range set.policies {
		result[index] = FrozenPolicy{model: policy.model, rules: make([]frozenRule, len(policy.rules)), canonical: append([]byte(nil), policy.canonical...), scope: policy.scope, scopeBinding: policy.scopeBinding, facts: append([]frozenFact(nil), policy.facts...)}
		for ruleIndex, rule := range policy.rules {
			result[index].rules[ruleIndex] = cloneFrozenRule(rule)
		}
	}
	return result
}

// BuildGeneratedPolicySet invokes every generated policy factory exactly once
// for this call. No result is cached in package, application, or engine state.
func BuildGeneratedPolicySet[A any](bindings ApplicationBindings[A], actor A) (GeneratedPolicySet, error) {
	models, err := validateGeneratedPolicyGraph(bindings)
	if err != nil {
		return GeneratedPolicySet{}, err
	}
	policies := make([]FrozenPolicy, 0, len(models))
	for _, pkg := range bindings.packages {
		for _, binding := range pkg.policies {
			policy, err := binding.build(actor)
			if err != nil {
				return GeneratedPolicySet{}, fmt.Errorf("generated policy set: model %x factory: %w", binding.model, err)
			}
			if policy.View().ModelID() != binding.model {
				return GeneratedPolicySet{}, fmt.Errorf("generated policy set: model %x factory returned policy for %x", binding.model, policy.View().ModelID())
			}
			policies = append(policies, policy)
		}
	}
	operations, err := buildOperationPolicies(bindings, policies)
	if err != nil {
		return GeneratedPolicySet{}, err
	}
	if _, err := buildAggregatePolicies(bindings, policies); err != nil {
		return GeneratedPolicySet{}, err
	}
	return GeneratedPolicySet{generation: bindings.generation, policies: policies, operations: operations}, nil
}

// ValidateGeneratedPolicyBindings checks that bindings are stamped, that every
// package matches their generation, and that each model has at most one
// complete policy binding. It returns the bound models in binding order. It is
// called by the golem runtime; applications do not call it directly.
func ValidateGeneratedPolicyBindings[A any](bindings ApplicationBindings[A]) ([]ModelID, error) {
	return validateGeneratedPolicyGraph(bindings)
}

// BuildGeneratedModelPolicy runs the policy factory of model for actor and
// returns the frozen policy with its operation-scoped policies keyed by
// OperationID. It fails when the bindings are invalid, model has no policy
// binding, the factory fails, or the factory returns a policy for another
// model. It is called by the golem runtime; applications do not call it
// directly.
func BuildGeneratedModelPolicy[A any](bindings ApplicationBindings[A], model ModelID, actor A) (FrozenPolicy, map[OperationID]FrozenPolicy, error) {
	if _, err := validateGeneratedPolicyGraph(bindings); err != nil {
		return FrozenPolicy{}, nil, err
	}
	for _, pkg := range bindings.packages {
		for _, binding := range pkg.policies {
			if binding.model != model {
				continue
			}
			policy, err := binding.build(actor)
			if err != nil {
				return FrozenPolicy{}, nil, fmt.Errorf("generated policy set: model %x factory: %w", binding.model, err)
			}
			if policy.View().ModelID() != binding.model {
				return FrozenPolicy{}, nil, fmt.Errorf("generated policy set: model %x factory returned policy for %x", binding.model, policy.View().ModelID())
			}
			grouped, err := buildOperationPolicies(bindings, []FrozenPolicy{policy})
			if err != nil {
				return FrozenPolicy{}, nil, err
			}
			operations := make(map[OperationID]FrozenPolicy, len(grouped))
			for operation, merged := range grouped {
				operations[operation] = merged[0]
			}
			return policy, operations, nil
		}
	}
	return FrozenPolicy{}, nil, fmt.Errorf("generated policy set: model %x has no policy binding", model)
}

func validateGeneratedPolicyGraph[A any](bindings ApplicationBindings[A]) ([]ModelID, error) {
	if bindings.generation == (SchemaDigest{}) {
		return nil, fmt.Errorf("generated policy set: application bindings are unstamped")
	}
	seen := make(map[ModelID]struct{})
	models := make([]ModelID, 0)
	for packageIndex, pkg := range bindings.packages {
		if pkg.generation != bindings.generation {
			return nil, fmt.Errorf("generated policy set: package %d generation mismatch", packageIndex)
		}
		for bindingIndex, binding := range pkg.policies {
			if binding.model == (ModelID{}) || binding.build == nil {
				return nil, fmt.Errorf("generated policy set: package %d binding %d is incomplete", packageIndex, bindingIndex)
			}
			if _, duplicate := seen[binding.model]; duplicate {
				return nil, fmt.Errorf("generated policy set: duplicate policy binding for model %x", binding.model)
			}
			seen[binding.model] = struct{}{}
			models = append(models, binding.model)
		}
	}
	return models, nil
}

type generatedBindingError string

func (err generatedBindingError) Error() string { return string(err) }

const errGeneratedBindingType generatedBindingError = "generated binding received an incompatible opaque value"
