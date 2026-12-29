package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
)

func TestSQLiteRuntimeWriterAdmissionBeforePoolCheckout(t *testing.T) {
	fixture := sqliteRestoreFixture(t)
	database := fixture.applicationConfig.Database.UnsafeSQLX()
	database.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(fixture.ctx, 5*time.Second)
	defer cancel()

	system := fixture.app.System()
	input := func(id byte) golem.CreateInput[policyFactRuntimePost] {
		return golem.GeneratedCreateInput[policyFactRuntimePost](fixture.schema.Post,
			golem.GeneratedCreateFieldValue(fixture.schema.Post, fixture.postID, golem.UUID{15: id}),
			golem.GeneratedCreateFieldValue(fixture.schema.Post, fixture.authorID, golem.UUID{15: 1}),
			golem.GeneratedCreateFieldValue(fixture.schema.Post, fixture.title, "admitted writer"))
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- SystemTransaction(ctx, system, func(tx *SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error {
			_, err := SystemTxCreate(ctx, tx, fixture.posts, input(90))
			if err != nil {
				return err
			}
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("holder failed before writing: %v", err)
	case <-ctx.Done():
		t.Fatalf("holder did not reach transaction-bound write: %v", ctx.Err())
	}

	waiting, stopWaiting := context.WithTimeout(ctx, 100*time.Millisecond)
	before := database.Stats().WaitCount
	called := false
	err := SystemTransaction(waiting, system, func(*SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error {
		called = true
		return nil
	})
	stopWaiting()
	after := database.Stats().WaitCount
	close(release)
	if holderErr := <-done; holderErr != nil {
		t.Fatalf("holder commit: %v", holderErr)
	}
	if called || !errors.Is(err, context.DeadlineExceeded) || before != after {
		t.Fatalf("waiting writer: callback=%t error=%v pool wait count before=%d after=%d", called, err, before, after)
	}

	rollback := errors.New("test rollback")
	if err := SystemTransaction(ctx, system, func(*SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error {
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("transaction rollback: %v", err)
	}
	if _, err := SystemCreate(ctx, system, fixture.posts, input(91)); err != nil {
		t.Fatalf("standalone write after rollback: %v", err)
	}
}
