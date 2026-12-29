package runtime

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
)

func TestSQLiteWriterReentryInInlineHook(t *testing.T) {
	var fixture mutationResultFixture
	var hookContext context.Context
	var refused, afterCommit bool
	fixture = newMutationResultFixtureWithHooks(t, MutationLimits{}, func(schema schematest.Fixture, _ golem.TextField[mutationResultPost, string]) []golem.HookBinding[mutationResultActor] {
		after := golem.GeneratedAfterHookBinding[mutationResultActor, mutationResultPost, golem.CreateHookResult[mutationResultPost]](
			schema.Post, golem.HookCreate, func(ctx context.Context, _ golem.CreateHookResult[mutationResultPost]) error {
				hookContext = ctx
				bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
				defer cancel()
				err := SystemTransaction(bounded, fixture.app.System(), func(*SystemTx[mutationResultPrincipal, mutationResultActor]) error {
					return errors.New("standalone system callback unexpectedly entered")
				}, golem.RetryConflicts(3))
				refused = errors.Is(err, providerhandle.ErrMutationWriterReentry) && errors.Is(err, golem.CodeBadUserInput)
				if !refused {
					return fmt.Errorf("inline hook standalone transaction: %w", err)
				}
				return nil
			})
		committed := golem.GeneratedAfterCommitHookBinding[mutationResultActor, mutationResultPost, golem.CreateHookResult[mutationResultPost]](
			schema.Post, golem.HookCreate, func(context.Context, golem.CreateHookResult[mutationResultPost]) error {
				bounded, cancel := context.WithTimeout(hookContext, 250*time.Millisecond)
				defer cancel()
				return SystemTransaction(bounded, fixture.app.System(), func(tx *SystemTx[mutationResultPrincipal, mutationResultActor]) error {
					_, err := SystemTxCreate(bounded, tx, fixture.postDescriptor, fixture.createPost(83, golem.UUID{15: 1}, "after-commit"))
					afterCommit = err == nil
					return err
				})
			})
		return []golem.HookBinding[mutationResultActor]{after, committed}
	}, func(_ context.Context, failure golem.AfterCommitFailure) {
		t.Errorf("after-commit hook failed: %+v", failure)
	})
	fixture.app.writerAdmission = &sqliteImmediateAdmissionFixture{writer: make(chan struct{}, 1)}
	caller := mustMutationResultCaller(t, fixture)
	_, err := CallerCreate(t.Context(), caller, fixture.postDescriptor, fixture.createPost(81, golem.UUID{15: 1}, "outer"))
	if err != nil || !refused || !afterCommit {
		t.Fatalf("create error=%v refused=%t afterCommit=%t", err, refused, afterCommit)
	}
}

func TestSQLiteWriterReentryFromMCPTransactionContext(t *testing.T) {
	fixture := newMutationResultFixture(t)
	fixture.app.writerAdmission = &sqliteImmediateAdmissionFixture{writer: make(chan struct{}, 1)}
	caller := mustMutationResultCaller(t, fixture)
	err := WithCallerMutationTransaction(t.Context(), caller, func(ctx context.Context, tx *CallerTx[mutationResultPrincipal, mutationResultActor], _ *Caller[mutationResultPrincipal, mutationResultActor]) error {
		ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		_, err := CallerCreate(ctx, caller, fixture.postDescriptor, fixture.createPost(81, golem.UUID{15: 1}, "standalone"))
		if !errors.Is(err, providerhandle.ErrMutationWriterReentry) || !errors.Is(err, golem.CodeBadUserInput) {
			return fmt.Errorf("captured standalone caller error: %w", err)
		}
		_, err = CallerTxCreate(ctx, tx, fixture.postDescriptor, fixture.createPost(82, golem.UUID{15: 1}, "bound"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	if err := fixture.app.database.SelectContext(t.Context(), &titles, "SELECT title FROM posts WHERE title IN ('standalone', 'bound')"); err != nil ||
		len(titles) != 1 || titles[0] != "bound" {
		t.Fatalf("persisted titles=%v error=%v", titles, err)
	}
}
