package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/commitreport"
)

func TestMCPCommitAttemptRemainsUnknownWhenContextEnds(t *testing.T) {
	pending, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, report := commitreport.Install(pending)
	commitFailure := errors.New("connection ended during commit")
	commit := reportUnknownCommit(ctx, func() error {
		cancel()
		return commitFailure
	}, nil)
	if err := commit(); !errors.Is(err, commitFailure) {
		t.Fatalf("commit error = %v", err)
	}
	if state, ok := report.State(); !ok || state != "UNKNOWN" {
		t.Fatalf("ended context lost the unknown commit: %q, %t", state, ok)
	}
}

func TestCallerMutationTransactionSharesBoundCallerAndCustomDispatch(t *testing.T) {
	fixture := newMutationResultFixture(t)
	caller := mustMutationResultCaller(t, fixture)
	resolver := func() {}
	bindings, err := golem.GeneratedApplicationOperations(fixture.app.bindings,
		golem.GeneratedCustomMutationOperation("mcp-transaction-fixture", resolver))
	if err != nil {
		t.Fatal(err)
	}
	fixture.app.bindings = bindings
	ctx := context.Background()
	rollback := errors.New("record refused")
	var retained *Caller[mutationResultPrincipal, mutationResultActor]
	var retainedContext context.Context
	var calls, afterCommit int
	var resolverGrantEnded func() bool
	for _, reject := range []bool{true, false} {
		err := WithCallerMutationTransaction(ctx, caller, func(ctx context.Context, tx *CallerTx[mutationResultPrincipal, mutationResultActor], bound *Caller[mutationResultPrincipal, mutationResultActor]) error {
			calls++
			retained, retainedContext = bound, ctx
			if tx.caller != bound || bound.executor.transaction == nil {
				return errors.New("caller and transaction do not share their binding")
			}
			if _, err := CallerTxCreate(ctx, tx, fixture.postDescriptor, fixture.createPost(81, golem.UUID{15: 1}, "claim")); err != nil {
				return err
			}
			if _, err := DispatchCallerOperation(ctx, bound, resolver, func(ctx context.Context, scoped *Caller[mutationResultPrincipal, mutationResultActor]) (any, error) {
				return CallerCreate(ctx, scoped, fixture.postDescriptor, fixture.createPost(82, golem.UUID{15: 1}, "effect"))
			}); err != nil {
				return err
			}
			leases := bound.executor.operationWrites.leases
			if len(leases) == 0 || leases[len(leases)-1].OperationEnded() {
				return errors.New("custom resolver released its write lease before outer commit")
			}
			resolverGrantEnded = leases[len(leases)-1].OperationEnded
			if _, err := CallerTxCreate(ctx, tx, fixture.postDescriptor, fixture.createPost(83, golem.UUID{15: 1}, "record")); err != nil {
				return err
			}
			state, err := bound.executor.mutationState()
			if err != nil {
				return err
			}
			if err := state.addAfterCommit(ctx, golem.HookCreate, fixture.postDescriptor.Metadata().ModelID(), func(context.Context) error {
				afterCommit++
				return nil
			}); err != nil {
				return err
			}
			if afterCommit != 0 {
				return errors.New("commit action ran inside the callback")
			}
			if reject {
				return rollback
			}
			return nil
		})
		if reject && !errors.Is(err, rollback) || !reject && err != nil {
			t.Fatalf("reject=%t transaction error=%v", reject, err)
		}
		if resolverGrantEnded == nil || !resolverGrantEnded() {
			t.Fatal("custom resolver write lease survived transaction completion")
		}
		count, callbacks := 3, 1
		if reject {
			count, callbacks = 0, 0
		}
		var rows int
		if err := fixture.app.database.GetContext(ctx, &rows, `SELECT COUNT(*) FROM posts WHERE title IN ('claim','effect','record')`); err != nil || rows != count || afterCommit != callbacks {
			t.Fatalf("reject=%t rows=%d afterCommit=%d err=%v", reject, rows, afterCommit, err)
		}
		if _, err := CallerCreate(retainedContext, retained, fixture.postDescriptor, fixture.createPost(84, golem.UUID{15: 1}, "escaped")); err == nil {
			t.Fatal("escaped bound caller wrote after callback")
		}
	}
	if calls != 2 {
		t.Fatalf("callback attempts=%d, want one per invocation", calls)
	}
}
