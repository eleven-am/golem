package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
)

func TestSQLiteQueueWriterAdmissionAndTransactionReuse(t *testing.T) {
	fixture := sqliteRestoreFixture(t)
	database := fixture.applicationConfig.Database.UnsafeSQLX()
	database.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(fixture.ctx, 5*time.Second)
	defer cancel()
	store, err := fixture.app.queueStoreFor()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	request := queueprovider.EnqueueRequest{ID: "tx-job", Type: "admission", Payload: []byte("{}"), MaxAttempts: 1}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- SystemTransaction(ctx, fixture.app.System(), func(tx *SystemTx[policyFactRuntimePrincipal, policyFactRuntimeActor]) error {
			executor, err := tx.system.executor.transactionFor(database)
			if err != nil {
				return err
			}
			if _, err := store.Enqueue(ctx, executor, request); err != nil {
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
		t.Fatalf("transaction-bound enqueue failed: %v", err)
	case <-ctx.Done():
		t.Fatal("transaction-bound enqueue did not reuse admission")
	}
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Errorf("transaction commit: %v", err)
			return
		}
		if _, err := store.Inspect(ctx, request.ID); err != nil {
			t.Errorf("inspect committed queue job: %v", err)
		}
	}()
	for _, contender := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"claim", func(ctx context.Context) error {
			_, err := store.Claim(ctx, queueprovider.ClaimOptions{Types: []string{"admission"}, Limit: 1, LeaseDuration: time.Minute})
			return err
		}},
		{"enqueue", func(ctx context.Context) error {
			standalone := request
			standalone.ID = "standalone-job"
			_, err := store.Enqueue(ctx, nil, standalone)
			return err
		}},
		{"cancel", func(ctx context.Context) error {
			_, err := store.Cancel(ctx, nil, request.ID)
			return err
		}},
		{"promote", func(ctx context.Context) error {
			_, err := store.Promote(ctx, nil, request.ID, 1, true)
			return err
		}},
	} {
		waitCount := database.Stats().WaitCount
		pending, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		err := contender.run(pending)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || database.Stats().WaitCount != waitCount {
			t.Errorf("queue %s did not wait at writer admission before pool checkout: %v", contender.name, err)
		}
	}
}
