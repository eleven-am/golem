package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/eleven-am/golem/go/golem"
)

var errHookExecutorExpired = errors.New("P4_RUNTIME_HOOK_EXECUTOR: executor used after its hook returned")

var errTransactionCallEnded = errors.New("P4_RUNTIME_TRANSACTION: transaction used after its callback returned")

var errTransactionConcurrentUse = errors.New("P4_RUNTIME_TRANSACTION: transaction used concurrently; a transaction serves one call chain at a time")

var errTransactionOperationNotAdmitted = errors.New("P4_RUNTIME_TRANSACTION: statement ran outside an admitted transaction operation")

var errTxOperationEnded = errors.New("P5_CUSTOM_OPERATION: operation has ended")

type usageGate struct {
	mu       sync.Mutex
	idle     sync.Cond
	closed   bool
	inFlight int
}

func (gate *usageGate) enter() bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.closed {
		return false
	}
	gate.inFlight++
	return true
}

func (gate *usageGate) leave() {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.inFlight--
	if gate.inFlight == 0 {
		gate.idle.Broadcast()
	}
}

func (gate *usageGate) close() {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.closed = true
	if gate.idle.L == nil {
		gate.idle.L = &gate.mu
	}
	for gate.inFlight > 0 {
		gate.idle.Wait()
	}
}

func (gate *usageGate) isClosed() bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.closed
}

func (gate *usageGate) init() *usageGate {
	gate.idle.L = &gate.mu
	return gate
}

type hookExecutorGate struct {
	usage *usageGate
	held  *heldWrite
}

type heldWrite struct {
	scope   *heldWrite
	binding *executionBinding
	owner   *heldWrite
	hook    bool
	calls   *usageGate
	active  atomic.Bool
}

type heldWriteKey struct{}

func innermostHeldWrite(ctx context.Context) *heldWrite {
	if ctx == nil {
		return nil
	}
	held, _ := ctx.Value(heldWriteKey{}).(*heldWrite)
	return held
}

func heldWriteFor(ctx context.Context, binding *executionBinding) *heldWrite {
	for held := innermostHeldWrite(ctx); held != nil; held = held.scope {
		if held.binding == binding {
			return held
		}
	}
	return nil
}

func (held *heldWrite) descendsFrom(ancestor *heldWrite) bool {
	if ancestor == nil {
		return true
	}
	for current := held; current != nil; current = current.owner {
		if current == ancestor {
			return true
		}
	}
	return false
}

func newHookExecutorGate(ctx context.Context, binding *executionBinding) *hookExecutorGate {
	return &hookExecutorGate{usage: (&usageGate{}).init(), held: heldWriteFor(ctx, binding)}
}

func (binding *executionBinding) beginCall(ctx context.Context) (context.Context, func(), error) {
	if binding == nil || !binding.scoped {
		return ctx, func() {}, nil
	}
	return binding.acquire(ctx, heldWriteFor(ctx, binding), nil)
}

type transactionCall struct {
	binding *executionBinding
	scope   *usageGate
}

func transactionOperation[R any](ctx context.Context, call transactionCall, run func(context.Context) (R, error)) (R, error) {
	var zero R
	if call.scope != nil {
		if !call.scope.enter() {
			return zero, errTxOperationEnded
		}
		defer call.scope.leave()
	}
	ctx, endCall, err := call.binding.beginCall(ctx)
	if err != nil {
		return zero, err
	}
	defer endCall()
	return run(ctx)
}

func (transaction *CallerTx[P, A]) binding() transactionCall {
	if transaction == nil || transaction.caller == nil {
		return transactionCall{}
	}
	return transactionCall{binding: transaction.caller.executor, scope: transaction.scope}
}

func (transaction *SystemTx[P, A]) binding() transactionCall {
	if transaction == nil {
		return transactionCall{}
	}
	return transactionCall{binding: transaction.system.executor, scope: transaction.scope}
}

type foundRowResult[M any] struct {
	row   golem.Row[M]
	found bool
}

func foundRow[M any](result foundRowResult[M], err error) (golem.Row[M], bool, error) {
	return result.row, result.found, err
}

func (binding *executionBinding) requireAdmitted(ctx context.Context) error {
	if binding == nil || !binding.scoped {
		return nil
	}
	held := heldWriteFor(ctx, binding)
	if held == nil || held.hook || held.calls.isClosed() {
		return errTransactionOperationNotAdmitted
	}
	return nil
}

func (binding *executionBinding) beginHookExecutorCall(ctx context.Context, captured *heldWrite) (context.Context, func(), error) {
	if binding == nil || !binding.scoped {
		return ctx, func() {}, nil
	}
	start := captured
	if held := heldWriteFor(ctx, binding); held != nil && held.descendsFrom(captured) {
		start = held
	}
	return binding.acquire(ctx, start, captured)
}

func (binding *executionBinding) acquire(ctx context.Context, start, floor *heldWrite) (context.Context, func(), error) {
	owner := start
	for owner != nil {
		if owner.calls.enter() {
			if owner.active.CompareAndSwap(false, true) {
				break
			}
			owner.calls.leave()
			return ctx, nil, errTransactionConcurrentUse
		}
		if owner == floor {
			return ctx, nil, errHookExecutorExpired
		}
		if owner.hook && owner.owner != nil {
			owner = owner.owner
		}
		owner = owner.owner
	}
	if owner == nil {
		if !binding.calls.enter() {
			return ctx, nil, errTransactionCallEnded
		}
		if !binding.serving.CompareAndSwap(false, true) {
			binding.calls.leave()
			return ctx, nil, errTransactionConcurrentUse
		}
	}
	held := &heldWrite{scope: innermostHeldWrite(ctx), binding: binding, owner: owner, calls: (&usageGate{}).init()}
	if ctx != nil {
		ctx = binding.writerLease.Context(context.WithValue(ctx, heldWriteKey{}, held))
	}
	return ctx, held.end, nil
}

func (held *heldWrite) end() {
	held.calls.close()
	if held.owner != nil {
		held.owner.active.Store(false)
		held.owner.calls.leave()
		return
	}
	held.binding.serving.Store(false)
	held.binding.calls.leave()
}

func (binding *executionBinding) closeCalls() {
	if binding != nil {
		binding.calls.close()
	}
}

func openHookScope(ctx context.Context) (context.Context, func()) {
	var scopes []*heldWrite
	seen := map[*executionBinding]bool{}
	for held := innermostHeldWrite(ctx); held != nil; held = held.scope {
		if seen[held.binding] {
			continue
		}
		seen[held.binding] = true
		if held.hook || held.calls.isClosed() {
			continue
		}
		scope := &heldWrite{scope: innermostHeldWrite(ctx), binding: held.binding, owner: held, hook: true, calls: (&usageGate{}).init()}
		ctx = context.WithValue(ctx, heldWriteKey{}, scope)
		scopes = append(scopes, scope)
	}
	return ctx, func() {
		for _, scope := range scopes {
			scope.calls.close()
		}
	}
}

func withinHookScope[R any](ctx context.Context, run func(context.Context) (R, error)) (R, error) {
	ctx, closeScope := openHookScope(ctx)
	defer closeScope()
	return run(ctx)
}

func invokeMutationBeforeHooks[A any](ctx context.Context, bindings golem.ApplicationBindings[A], request golem.RuntimeMutationHookRequest, validate func(golem.RuntimeMutationHookRequest) error) (golem.RuntimeMutationHookRequest, error) {
	return withinHookScope(ctx, func(ctx context.Context) (golem.RuntimeMutationHookRequest, error) {
		return golem.RuntimeInvokeMutationBeforeHooks(ctx, bindings, request, validate)
	})
}

func invokeReadBeforeHooks[A any](ctx context.Context, bindings golem.ApplicationBindings[A], request golem.RuntimeReadHookRequest, validate func(golem.RuntimeReadHookRequest) error) (golem.RuntimeReadHookRequest, error) {
	return withinHookScope(ctx, func(ctx context.Context) (golem.RuntimeReadHookRequest, error) {
		return golem.RuntimeInvokeReadBeforeHooks(ctx, bindings, request, validate)
	})
}

func invokeReadResultHooks[A any](ctx context.Context, bindings golem.ApplicationBindings[A], result golem.RuntimeReadHookResult) error {
	_, err := withinHookScope(ctx, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, golem.RuntimeInvokeReadResultHooks(ctx, bindings, result)
	})
	return err
}

func invokeHooks[A any](ctx context.Context, bindings golem.ApplicationBindings[A], model golem.ModelID, operation golem.HookOperation, phase golem.HookPhase, payload any) error {
	_, err := withinHookScope(ctx, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, golem.RuntimeInvokeHooks(ctx, bindings, model, operation, phase, payload)
	})
	return err
}
