package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	providertestphysical "github.com/eleven-am/golem/go/internal/physical"
	providertesthandle "github.com/eleven-am/golem/go/internal/provider/handle"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	providerapi "github.com/eleven-am/golem/go/provider"
	"github.com/eleven-am/golem/go/queue"
	"github.com/jmoiron/sqlx"
)

func idleQueueConfig(t *testing.T) *QueueConfig {
	t.Helper()
	registry := queue.NewRegistry()
	if _, err := queue.Register(registry, queue.Definition[queueGatePayload]{
		Type:   "gate.open_retry",
		Handle: func(context.Context, queue.Job[queueGatePayload]) error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	return &QueueConfig{Registry: registry, Limits: queue.DefaultLimits()}
}

type queueOpenAttempt struct {
	path        string
	schema      schematest.Fixture
	queueConfig *QueueConfig
	locker      chan *sqlx.Conn
	failures    chan observe.Observation
}

func newQueueOpenAttempt(t *testing.T) *queueOpenAttempt {
	t.Helper()
	return &queueOpenAttempt{
		path:        filepath.Join(t.TempDir(), "locked.db"),
		schema:      schematest.New(t),
		queueConfig: idleQueueConfig(t),
		locker:      make(chan *sqlx.Conn, 1),
		failures:    make(chan observe.Observation, 64),
	}
}

func (open *queueOpenAttempt) observer() observe.Observer {
	return observerFunc(func(_ context.Context, value observe.Observation) {
		if value.QueueType() != "schema" {
			return
		}
		select {
		case open.failures <- value:
		default:
		}
	})
}

func (open *queueOpenAttempt) acquire(t *testing.T) func(*sqlx.DB) error {
	return func(*sqlx.DB) error {
		database, err := testproviders.SQLite().Open(context.Background(), "file:"+open.path)
		if err != nil {
			return err
		}
		t.Cleanup(func() { _ = database.Close() })
		locker, err := database.Connx(context.Background())
		if err != nil {
			return err
		}
		open.locker <- locker
		_, err = locker.ExecContext(context.Background(), "BEGIN IMMEDIATE")
		return err
	}
}

func (open *queueOpenAttempt) release(t *testing.T) {
	t.Helper()
	var locker *sqlx.Conn
	select {
	case locker = <-open.locker:
	default:
		return
	}
	if _, err := locker.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
}

type queueOpenResult struct {
	fixture transactionFixture
	err     error
}

func (open *queueOpenAttempt) openInBackground(t *testing.T, ctx context.Context) <-chan queueOpenResult {
	done := make(chan queueOpenResult, 1)
	go func() {
		fixture, err := attemptTransactionFixture(t, ctx, open.schema, open.path, open.queueConfig, fixtureOptions{observer: open.observer(), beforeOpen: open.acquire(t)})
		done <- queueOpenResult{fixture, err}
	}()
	return done
}

func TestOpenRetriesQueueStorageWhileTheDatabaseIsWriteLocked(t *testing.T) {
	open := newQueueOpenAttempt(t)
	done := open.openInBackground(t, context.Background())
	select {
	case value := <-open.failures:
		if value.Outcome() != observe.OutcomeFailure {
			t.Fatalf("schema observation %#v", value)
		}
	case value := <-done:
		open.release(t)
		t.Fatalf("Open returned while the database was write locked: %v", value.err)
	case <-time.After(30 * time.Second):
		open.release(t)
		t.Fatal("no schema failure observed while the database was write locked")
	}
	open.release(t)
	select {
	case value := <-done:
		if value.err != nil {
			t.Fatalf("Open failed after the lock was released: %v", value.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Open did not finish after the lock was released")
	}
}

func TestOpenQueueStorageRetryEndsAtTheContextDeadline(t *testing.T) {
	open := newQueueOpenAttempt(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	value := <-open.openInBackground(t, ctx)
	open.release(t)
	if code, _ := queue.CodeOf(value.err); code != queue.CodeStoreFailure {
		t.Fatalf("Open returned %v, want a store failure", value.err)
	}
	if !strings.Contains(value.err.Error(), "database is locked") {
		t.Fatalf("Open error %q does not carry the provider failure", value.err)
	}
	if ctx.Err() == nil {
		t.Fatal("Open returned before its deadline")
	}
	select {
	case <-open.failures:
	default:
		t.Fatal("Open gave up without a single retry observation")
	}
}

func TestOpenFailsAtOnceOnAnUnclassifiedQueueStorageError(t *testing.T) {
	open := newQueueOpenAttempt(t)
	errUnclassified := errors.New("disk exploded")
	_, err := attemptTransactionFixture(t, context.Background(), open.schema, open.path, open.queueConfig, fixtureOptions{observer: open.observer(), wrapBackend: failingQueueStorage(errUnclassified)})
	if code, _ := queue.CodeOf(err); code != queue.CodeStoreFailure {
		t.Fatalf("Open returned %v, want a store failure", err)
	}
	if !strings.Contains(err.Error(), errUnclassified.Error()) {
		t.Fatalf("Open error %q does not carry the store failure", err)
	}
	select {
	case value := <-open.failures:
		t.Fatalf("unclassified failure was retried: %#v", value)
	default:
	}
}

type observerFunc func(context.Context, observe.Observation)

func (observer observerFunc) ObserveGolem(ctx context.Context, value observe.Observation) {
	observer(ctx, value)
}

type failingQueueBackend struct {
	providertesthandle.Operations
	failure error
}

func (backend failingQueueBackend) QueueStoreAt(database *sqlx.DB, namespace providertestphysical.PhysicalName, unmanaged []providertestphysical.UnmanagedObject) (queueprovider.Store, error) {
	store, err := backend.Operations.QueueStoreAt(database, namespace, unmanaged)
	return failingEnsureStore{Store: store, failure: backend.failure}, err
}

type failingEnsureStore struct {
	queueprovider.Store
	failure error
}

func (store failingEnsureStore) EnsureSchema(context.Context) error { return store.failure }

func failingQueueStorage(failure error) func(*sqlx.DB) *providerapi.Database {
	return func(database *sqlx.DB) *providerapi.Database {
		metadata := providertesthandle.Metadata{Provider: golem.SQLite, MaximumOpen: 1, MaximumIdle: 1}
		adopted := providertesthandle.AdoptUnverifiedForTest(database, metadata, failingQueueBackend{Operations: testproviders.SQLite(), failure: failure})
		return (*providerapi.Database)(adopted)
	}
}
