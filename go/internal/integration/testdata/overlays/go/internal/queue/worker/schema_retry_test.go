package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

func idleRegistry(t *testing.T) *queue.Registry {
	t.Helper()
	registry := queue.NewRegistry()
	register(t, registry, queue.Definition[gatePayload]{
		Type:   "gate.schema.idle",
		Handle: func(context.Context, queue.Job[gatePayload]) error { return nil },
	})
	return registry
}

func runInBackground(t *testing.T, worker *Worker, ctx context.Context) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	return done
}

func awaitRunResult(t *testing.T, done <-chan error, within time.Duration, reason string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(within):
		t.Fatalf("Run did not return: %s", reason)
		return nil
	}
}

func TestRunRetriesSchemaSetupWhileTheDatabaseIsWriteLocked(t *testing.T) {
	fixture := newHarness(t)
	registry := queue.NewRegistry()
	handled := make(chan struct{}, 1)
	jobType := register(t, registry, queue.Definition[gatePayload]{
		Type:   "gate.schema.locked",
		Handle: func(context.Context, queue.Job[gatePayload]) error { handled <- struct{}{}; return nil },
	})
	locker, err := fixture.database.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()
	if _, err := locker.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	failures := make(chan observe.Observation, 16)
	observer := queueObserverFunc(func(_ context.Context, value observe.Observation) {
		if value.QueueType() == schemaQueueType {
			failures <- value
		}
	})
	worker, err := New(fixture.store, registry, gateLimits(), golem.SQLite, observer, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runInBackground(t, worker, ctx)
	select {
	case value := <-failures:
		if value.QueueType() != schemaQueueType || value.Outcome() != observe.OutcomeFailure {
			t.Fatalf("unexpected observation %#v", value)
		}
	case err := <-done:
		t.Fatalf("Run returned while the database was write locked: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("no schema failure observed while the database was write locked")
	}
	if _, err := locker.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	identity := fixture.enqueue(t, newPending(t, jobType))
	awaitSignal(t, handled, "the job to be handled once the lock was released")
	awaitState(t, fixture, identity, queueprovider.StateSucceeded)
	cancel()
	if err := awaitRunResult(t, done, 30*time.Second, "cancellation after recovery"); err != nil {
		t.Fatalf("Run returned %v after cancellation", err)
	}
}

func TestRunEndsOnPermanentStorageFailure(t *testing.T) {
	for name, permanent := range map[string]error{
		"upgrade required": queueprovider.ErrStorageUpgradeRequired,
		"unrecognised":     queueprovider.ErrStorageUnrecognized,
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newHarness(t)
			store := stubStore{Store: fixture.store, ensure: func(context.Context) error { return permanent }}
			worker, err := New(store, idleRegistry(t), gateLimits(), golem.SQLite, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			done := runInBackground(t, worker, context.Background())
			err = awaitRunResult(t, done, 5*time.Second, "permanent storage failure")
			if code, _ := queue.CodeOf(err); code != queue.CodeStoreFailure {
				t.Fatalf("Run returned %v, want a store failure", err)
			}
		})
	}
}

func TestRunRetriesTransientSchemaFailureWithObservation(t *testing.T) {
	fixture := newHarness(t)
	var attempts atomic.Int32
	recovered := make(chan struct{})
	store := stubStore{Store: fixture.store, ensure: func(ctx context.Context) error {
		if attempts.Add(1) < 3 {
			return errors.New("database is locked")
		}
		defer close(recovered)
		return fixture.store.EnsureSchema(ctx)
	}}
	records := make(chan observe.Observation, 8)
	observer := queueObserverFunc(func(_ context.Context, value observe.Observation) { records <- value })
	_, stop := fixture.startObserved(t, store, idleRegistry(t), gateLimits(), golem.SQLite, observer)
	for _, value := range awaitObservations(t, records, 2, "two schema failures") {
		if value.QueueType() != schemaQueueType || value.Outcome() != observe.OutcomeFailure {
			t.Fatalf("schema failure observation=%#v", value)
		}
	}
	awaitSignal(t, recovered, "schema setup to succeed")
	stop()
	if attempts.Load() != 3 {
		t.Fatalf("EnsureSchema attempts=%d, want 3", attempts.Load())
	}
}

func TestRunStopsPromptlyWhenCancelledDuringSchemaRetryWait(t *testing.T) {
	fixture := newHarness(t)
	failed := make(chan struct{}, 1)
	store := stubStore{Store: fixture.store, ensure: func(context.Context) error {
		select {
		case failed <- struct{}{}:
		default:
		}
		return errors.New("database is locked")
	}}
	limits := gateLimits()
	limits.PollInterval = time.Hour
	worker, err := New(store, idleRegistry(t), limits, golem.SQLite, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runInBackground(t, worker, ctx)
	awaitSignal(t, failed, "the first schema failure")
	cancel()
	if err := awaitRunResult(t, done, 2*time.Second, "cancellation during the retry wait"); err != nil {
		t.Fatalf("Run returned %v, want nil", err)
	}
}

type fixedFaultClassifier providerfault.Kind

func (classifier fixedFaultClassifier) ClassifyProviderFault(error) providerfault.Kind {
	return providerfault.Kind(classifier)
}

func TestClassifiedTransientRetryCoversUnavailableAndInterference(t *testing.T) {
	for name, kind := range map[string]providerfault.Kind{
		"unavailable":  providerfault.Unavailable,
		"interference": providerfault.Interference,
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newHarness(t)
			var attempts atomic.Int32
			store := stubStore{Store: fixture.store, ensure: func(ctx context.Context) error {
				if attempts.Add(1) < 3 {
					return errors.New("connection refused")
				}
				return fixture.store.EnsureSchema(ctx)
			}}
			worker, err := New(store, idleRegistry(t), gateLimits(), golem.SQLite, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := worker.EnsureStorage(ctx, nil, RetryClassifiedTransient(fixedFaultClassifier(kind))); err != nil {
				t.Fatalf("EnsureStorage returned %v", err)
			}
			if attempts.Load() != 3 {
				t.Fatalf("attempts=%d, want 3", attempts.Load())
			}
		})
	}
}

func TestClassifiedTransientRetryFailsAtOnceOnUnclassifiedFailure(t *testing.T) {
	fixture := newHarness(t)
	var attempts atomic.Int32
	store := stubStore{Store: fixture.store, ensure: func(context.Context) error {
		attempts.Add(1)
		return errors.New("disk exploded")
	}}
	worker, err := New(store, idleRegistry(t), gateLimits(), golem.SQLite, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.EnsureStorage(context.Background(), nil, RetryClassifiedTransient(fixedFaultClassifier(providerfault.None))); err == nil {
		t.Fatal("unclassified failure was swallowed")
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts=%d, want 1", attempts.Load())
	}
}
