package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
)

func TestSQLiteWriterAdmissionBoundsReentryWithBackgroundContext(t *testing.T) {
	fixture := sqliteRestoreFixture(t)
	system := fixture.app.System()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	refused := make(chan error, 1)
	err := SystemTransaction(ctx, system, func(*SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error {
		go func() {
			refused <- SystemTransaction(context.Background(), system, func(*SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error {
				return errors.New("standalone transaction unexpectedly entered")
			})
		}()
		select {
		case err := <-refused:
			if fixture.app.backend.ClassifyProviderFault(err) != providerfault.Unavailable {
				return errors.Join(errors.New("standalone transaction did not return unavailable"), err)
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatalf("owned writer held during bounded re-entry: %v", err)
	}
	if err := SystemTransaction(ctx, system, func(*SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error { return nil }); err != nil {
		t.Fatalf("next standalone transaction after outer COMMIT: %v", err)
	}
}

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
	coordinator, coordinatorErr := fixture.app.eventCoordinator()
	if coordinatorErr != nil {
		t.Error(coordinatorErr)
	} else {
		claimOptions := eventprovider.ClaimOptions{Groups: 1, LeaseDuration: time.Minute}
		retention := eventprovider.RetentionPolicy{OlderThan: time.Now(), MaxRows: 1}
		for _, contender := range []struct {
			name string
			run  func(context.Context) error
		}{
			{"claim", func(ctx context.Context) error {
				_, err := coordinator.Claim(ctx, claimOptions)
				return err
			}},
			{"acknowledge", func(ctx context.Context) error {
				_, err := coordinator.Acknowledge(ctx, "missing", "token")
				return err
			}},
			{"retention", func(ctx context.Context) error {
				_, err := coordinator.RunRetention(ctx, retention)
				return err
			}},
		} {
			waitCount := database.Stats().WaitCount
			pending, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			err := contender.run(pending)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || database.Stats().WaitCount != waitCount {
				t.Errorf("outbox %s did not wait at writer admission before pool checkout: %v", contender.name, err)
			}
		}
	}
	recorder, recorderErr := fixture.app.cdcOutboxRecorder()
	if recorderErr != nil {
		t.Error(recorderErr)
	} else {
		waitCount := database.Stats().WaitCount
		pending, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		called := false
		err := recorder.within(pending, func(cdcOutboxExecer) error {
			called = true
			return nil
		})
		cancel()
		if called || !errors.Is(err, context.DeadlineExceeded) || database.Stats().WaitCount != waitCount {
			t.Errorf("CDC recorder did not stop at admission before pool checkout: callback=%t error=%v", called, err)
		}
	}
	close(release)
	if holderErr := <-done; holderErr != nil {
		t.Fatalf("holder commit: %v", holderErr)
	}
	if recorder != nil {
		rollback := errors.New("test CDC rollback")
		if err := recorder.within(ctx, func(cdcOutboxExecer) error { return rollback }); !errors.Is(err, rollback) {
			t.Fatalf("CDC recorder rollback: %v", err)
		}
		if err := recorder.within(ctx, func(cdcOutboxExecer) error { return nil }); err != nil {
			t.Fatalf("CDC recorder did not release admission after rollback: %v", err)
		}
	}
	if coordinator != nil {
		if _, err := coordinator.Claim(ctx, eventprovider.ClaimOptions{Groups: 1, LeaseDuration: time.Minute}); err != nil {
			t.Fatalf("outbox claim after commit: %v", err)
		}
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
