package postgresql

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/physical"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/internal/queue/provider/providertest"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

func TestClaimIsExclusiveUnderConcurrency(t *testing.T) {
	runQueueGate(t, providertest.ClaimIsExclusiveUnderConcurrency)
}

func TestSharedResourceCapacityIsAtomicAndWeighted(t *testing.T) {
	runQueueGate(t, providertest.SharedResourceCapacityIsAtomicAndWeighted)
}

func TestStaleTokenCannotTransition(t *testing.T) {
	runQueueGate(t, providertest.StaleTokenCannotTransition)
}

func TestExpiredLeaseIsReclaimedByOrdinaryClaim(t *testing.T) {
	runQueueGate(t, providertest.ExpiredLeaseIsReclaimedByOrdinaryClaim)
}

func TestExpiredLeaseCannotBeRenewed(t *testing.T) {
	runQueueGate(t, providertest.ExpiredLeaseCannotBeRenewed)
}

func TestExpiredLeaseCannotTransition(t *testing.T) {
	runQueueGate(t, providertest.ExpiredLeaseCannotTransition)
}

func TestUncountedRetryPreservesAttempt(t *testing.T) {
	runQueueGate(t, providertest.UncountedRetryPreservesAttempt)
}

func TestExpiredFinalAttemptFailsWithoutReexecution(t *testing.T) {
	runQueueGate(t, providertest.ExpiredFinalAttemptFailsWithoutReexecution)
}

func TestExpiredCanceledLeaseIsTerminalWithoutReexecution(t *testing.T) {
	runQueueGate(t, providertest.ExpiredCanceledLeaseIsTerminalWithoutReexecution)
}

func TestExpiredLeaseCancellationIsImmediate(t *testing.T) {
	runQueueGate(t, providertest.ExpiredLeaseCancellationIsImmediate)
}

func TestRetentionIsStateSelectiveAndPreservesLiveRows(t *testing.T) {
	runQueueGate(t, providertest.RetentionIsStateSelectiveAndPreservesLiveRows)
}

func TestFailedJobsCanBeDiscoveredAndRecovered(t *testing.T) {
	runQueueGate(t, providertest.FailedJobsCanBeDiscoveredAndRecovered)
}

func TestJobsCanBeListedCountedAndCanceledInBulk(t *testing.T) {
	runQueueGate(t, providertest.JobsCanBeListedCountedAndCanceledInBulk)
}

func TestCancellationIsDurableAndIdempotent(t *testing.T) {
	runQueueGate(t, providertest.CancellationIsDurableAndIdempotent)
}

func TestExclusiveKeyBlocksOnlyLiveHolders(t *testing.T) {
	runQueueGate(t, providertest.ExclusiveKeyBlocksOnlyLiveHolders)
}

func TestExclusiveKeyNeverDoubleLeasesUnderRace(t *testing.T) {
	runQueueGate(t, providertest.ExclusiveKeyNeverDoubleLeasesUnderRace)
}

func TestDedupeCoalescesActiveAndReleasesOnTerminal(t *testing.T) {
	runQueueGate(t, providertest.DedupeCoalescesActiveAndReleasesOnTerminal)
}

func TestTransactionalEnqueueIsAtomicWithCallerTransaction(t *testing.T) {
	runQueueGate(t, providertest.TransactionalEnqueueIsAtomicWithCallerTransaction)
}

func TestEnqueueReportsInsertedAndCoalescedState(t *testing.T) {
	runQueueGate(t, providertest.EnqueueReportsInsertedAndCoalescedState)
}

func TestQueueSchemaBootstrapIsIdempotent(t *testing.T) {
	runQueueGate(t, func(t testing.TB, fixture providertest.Fixture) {
		if err := fixture.Store.EnsureSchema(context.Background()); err != nil {
			t.Fatal(err)
		}
		identity, err := queueprovider.NewIdentifier()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fixture.Store.Enqueue(context.Background(), nil, queueprovider.EnqueueRequest{ID: identity, Type: "gate.bootstrap", Payload: []byte(`{}`), MaxAttempts: 1}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPartialCurrentQueueSchemaRefusesResourceLeaseRepair(t *testing.T) {
	runQueueGate(t, func(t testing.TB, fixture providertest.Fixture) {
		store, ok := fixture.Store.(*queueStore)
		if !ok {
			t.Fatal("queue store has unexpected type")
		}
		for _, column := range []string{"resource_name", "resource_cost", "resource_capacity"} {
			if _, err := fixture.Database.ExecContext(context.Background(), `ALTER TABLE `+store.table()+` DROP COLUMN "`+column+`"`); err != nil {
				t.Fatal(err)
			}
		}
		if err := fixture.Store.EnsureSchema(context.Background()); !errors.Is(err, queueprovider.ErrStorageUnrecognized) {
			t.Fatalf("partial current schema was repaired: %v", err)
		}
		var columns int
		if err := fixture.Database.GetContext(context.Background(), &columns, `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=$1 AND table_name='golem_queue' AND column_name IN ('resource_name','resource_cost','resource_capacity')`, string(store.namespace)); err != nil || columns != 0 {
			t.Fatalf("resource snapshot columns=%d error=%v", columns, err)
		}
	})
}

func TestCancelUsesTimeAfterRowLock(t *testing.T) {
	runQueueGate(t, func(t testing.TB, fixture providertest.Fixture) {
		store, ok := fixture.Store.(*queueStore)
		if !ok {
			t.Fatal("queue store has unexpected type")
		}
		ctx := context.Background()
		identity, err := queueprovider.NewIdentifier()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Enqueue(ctx, nil, queueprovider.EnqueueRequest{ID: identity, Type: "gate.cancel.lock", Payload: []byte(`{}`), MaxAttempts: 2}); err != nil {
			t.Fatal(err)
		}
		claimed, err := store.Claim(ctx, queueprovider.ClaimOptions{Types: []string{"gate.cancel.lock"}, Limit: 1, LeaseDuration: 250 * time.Millisecond})
		if err != nil || len(claimed) != 1 {
			t.Fatalf("claim=%#v error=%v", claimed, err)
		}
		transaction, err := fixture.Database.Beginx()
		if err != nil {
			t.Fatal(err)
		}
		defer transaction.Rollback()
		var locked string
		if err := transaction.GetContext(ctx, &locked, `SELECT "id" FROM `+store.table()+` WHERE "id"=$1 FOR UPDATE`, identity); err != nil {
			t.Fatal(err)
		}
		result := make(chan queueprovider.CancelResult, 1)
		failure := make(chan error, 1)
		go func() {
			canceled, cancelErr := store.Cancel(ctx, nil, identity)
			result <- canceled
			failure <- cancelErr
		}()
		awaitRowLockWaiter(t, fixture, store.table())
		awaitDatabaseClockPastLease(t, fixture, store.table(), identity)
		if err := transaction.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-failure; err != nil {
			t.Fatal(err)
		}
		if canceled := <-result; !canceled.Changed || !canceled.Terminal {
			t.Fatalf("post-lock cancellation=%#v", canceled)
		}
	})
}

func awaitRowLockWaiter(t testing.TB, fixture providertest.Fixture, table string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := fixture.Database.GetContext(context.Background(), &waiting, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock' AND strpos(query,$1)>0`, table); err != nil {
			t.Fatal(err)
		}
		if waiting != 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("cancellation never blocked on the locked row")
		}
		time.Sleep(time.Millisecond)
	}
}

func awaitDatabaseClockPastLease(t testing.TB, fixture providertest.Fixture, table, identity string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var expired bool
		if err := fixture.Database.GetContext(context.Background(), &expired, `SELECT clock_timestamp()>"lease_until" FROM `+table+` WHERE "id"=$1`, identity); err != nil {
			t.Fatal(err)
		}
		if expired {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("database clock never passed the lease")
		}
		time.Sleep(time.Millisecond)
	}
}

func runQueueGate(t *testing.T, gate func(testing.TB, providertest.Fixture)) {
	t.Helper()
	for _, profile := range []struct{ name, environment string }{
		{name: "c", environment: "GOLEM_TEST_POSTGRES_DSN"},
		{name: "linguistic", environment: "GOLEM_TEST_POSTGRES_LINGUISTIC_DSN"},
	} {
		t.Run(profile.name, func(t *testing.T) {
			dsn := testenv.DisposablePostgreSQL(t, profile.environment)
			gate(t, newQueueFixture(t, dsn))
		})
	}
}

func newQueueFixture(t *testing.T, dsn string) providertest.Fixture {
	t.Helper()
	ctx := context.Background()
	provider := New()
	database, _, err := provider.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	identity, err := queueprovider.NewIdentifier()
	if err != nil {
		t.Fatal(err)
	}
	namespace := physical.PhysicalName("golem_queue_gate_" + strings.ReplaceAll(identity, "-", ""))
	if _, err := database.ExecContext(ctx, `CREATE SCHEMA "`+string(namespace)+`"`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "` + string(namespace) + `" CASCADE`)
	})
	store, err := provider.QueueStoreAt(database, namespace, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	return providertest.Fixture{Store: store, Database: database, ExpireLease: func(ctx context.Context, ids ...string) error {
		if len(ids) == 0 {
			return nil
		}
		marks := make([]string, len(ids))
		arguments := make([]any, len(ids))
		for index, identity := range ids {
			marks[index] = "$" + strconv.Itoa(index+1)
			arguments[index] = identity
		}
		_, err := database.ExecContext(ctx, `UPDATE `+physical.QualifiedIdentifier(namespace, "golem_queue")+` SET "lease_until"=clock_timestamp()-interval '1 hour',"available_at"=clock_timestamp()-interval '1 hour' WHERE "id" IN (`+strings.Join(marks, ",")+`) AND "status"='leased'`, arguments...)
		return err
	}, ReplaceIndex: func(ctx context.Context, shape providertest.IndexShape) error {
		if _, err := database.ExecContext(ctx, `DROP INDEX IF EXISTS `+physical.QualifiedIdentifier(namespace, physical.PhysicalName(shape.Name))); err != nil {
			return err
		}
		statement := `CREATE `
		if shape.Unique {
			statement += `UNIQUE `
		}
		statement += `INDEX "` + shape.Name + `" ON ` + physical.QualifiedIdentifier(namespace, "golem_queue") + ` ("` + strings.Join(shape.Columns, `","`) + `")`
		if shape.Predicate != "" {
			statement += ` WHERE ` + shape.Predicate
		}
		_, err := database.ExecContext(ctx, statement)
		return err
	}}
}

// TestQueueStorageIsToleratedByDriftDetection proves the lowered unmanaged
// allowlist admits the queue store's own relation into the reviewed system
// namespace. Removing it turns the queue table into drift.
func TestQueueStorageIsToleratedByDriftDetection(t *testing.T) {
	dsn := testenv.DisposablePostgreSQL(t, testenv.PostgreSQLDSNVariable)
	ctx := context.Background()
	provider := New()
	database, _, err := provider.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	const namespace = "golem_queue_drift"
	drop := func() {
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "` + namespace + `" CASCADE`)
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "_golem" CASCADE`)
	}
	drop()
	defer drop()
	allowlisted, err := provider.Lower(ctx, fixtureModel(), physical.LowerOptions{Namespace: namespace})
	if err != nil {
		t.Fatal(err)
	}
	bare := allowlisted
	bare.Unmanaged = nil
	if err := provider.ApplyInitial(ctx, database, allowlisted); err != nil {
		t.Fatal(err)
	}
	store, err := provider.QueueStore(database, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := provider.Verify(ctx, database, allowlisted); err != nil {
		t.Fatalf("allowlisted queue storage reported drift: %v", err)
	}
	if err := provider.Verify(ctx, database, bare); err == nil {
		t.Fatal("queue storage was tolerated without the unmanaged allowlist")
	}
}

func TestIdentityBoundIsOwnedByTheQueueContract(t *testing.T) {
	runQueueGate(t, providertest.IdentityBoundIsOwnedByTheQueueContract)
}

func TestMalformedDedupeIndexIsRefused(t *testing.T) {
	runQueueGate(t, providertest.MalformedDedupeIndexIsRefused)
}

func TestDedupedEnqueueSurvivesConcurrentTerminalTransition(t *testing.T) {
	runQueueGate(t, providertest.DedupedEnqueueSurvivesConcurrentTerminalTransition)
}

func TestQueueTableWithoutIdentityKeyIsRefused(t *testing.T) {
	runQueueGate(t, func(t testing.TB, fixture providertest.Fixture) {
		ctx := context.Background()
		store, ok := fixture.Store.(*queueStore)
		if !ok {
			t.Fatal("queue store has unexpected type")
		}
		var constraint string
		if err := fixture.Database.GetContext(ctx, &constraint, `SELECT con.conname FROM pg_catalog.pg_constraint con WHERE con.conrelid=$1::regclass AND con.contype='p'`, store.table()); err != nil {
			t.Fatal(err)
		}
		if _, err := fixture.Database.ExecContext(ctx, `ALTER TABLE `+store.table()+` DROP CONSTRAINT "`+constraint+`"`); err != nil {
			t.Fatal(err)
		}
		if err := store.EnsureSchema(ctx); !errors.Is(err, queueprovider.ErrStorageUnrecognized) {
			t.Fatalf("bootstrap accepted a queue table without its identity key: %v", err)
		}
	})
}

func TestReleasedQueueSchemaUpgradesInPlace(t *testing.T) {
	runQueueGate(t, func(t testing.TB, fixture providertest.Fixture) {
		ctx := context.Background()
		store, ok := fixture.Store.(*queueStore)
		if !ok {
			t.Fatal("queue store has unexpected type")
		}
		if _, err := fixture.Database.ExecContext(ctx, `DROP TABLE `+store.table()); err != nil {
			t.Fatal(err)
		}
		for _, statement := range []string{
			`CREATE TABLE IF NOT EXISTS ` + store.table() + ` ("id" TEXT PRIMARY KEY NOT NULL,"type" TEXT NOT NULL,"payload" BYTEA NOT NULL,"status" TEXT NOT NULL,"attempt_count" BIGINT NOT NULL DEFAULT 0,"max_attempts" BIGINT NOT NULL,"available_at" TIMESTAMPTZ NOT NULL,"lease_token" TEXT,"lease_until" TIMESTAMPTZ,"resource_name" TEXT,"resource_cost" BIGINT,"resource_capacity" BIGINT,"dedupe_key" TEXT,"exclusive_key" TEXT,"cancel_requested_at" TIMESTAMPTZ,"last_code" TEXT,"enqueued_at" TIMESTAMPTZ NOT NULL,"finished_at" TIMESTAMPTZ,"updated_at" TIMESTAMPTZ NOT NULL)`,
			`ALTER TABLE ` + store.table() + ` ADD COLUMN IF NOT EXISTS "resource_name" TEXT`,
			`ALTER TABLE ` + store.table() + ` ADD COLUMN IF NOT EXISTS "resource_cost" BIGINT`,
			`ALTER TABLE ` + store.table() + ` ADD COLUMN IF NOT EXISTS "resource_capacity" BIGINT`,
			`CREATE INDEX IF NOT EXISTS "golem_queue_claim" ON ` + store.table() + ` ("status","available_at","type")`,
			`CREATE UNIQUE INDEX IF NOT EXISTS "golem_queue_dedupe" ON ` + store.table() + ` ("dedupe_key") WHERE "status" IN ('pending','leased')`,
			`CREATE INDEX IF NOT EXISTS "golem_queue_exclusive" ON ` + store.table() + ` ("exclusive_key") WHERE "status"='leased'`,
			`INSERT INTO ` + store.table() + ` ("id","type","payload","status","max_attempts","available_at","dedupe_key","enqueued_at","updated_at") VALUES ('legacy-live','gate.legacy','\x7b7d','pending',5,now(),'legacy-live',now(),now())`,
			`INSERT INTO ` + store.table() + ` ("id","type","payload","status","attempt_count","max_attempts","available_at","dedupe_key","last_code","enqueued_at","finished_at","updated_at") VALUES ('legacy-done','gate.legacy','\x7b7d','succeeded',1,5,now(),'legacy-done','done',now(),now(),now())`,
		} {
			if _, err := fixture.Database.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.EnsureSchema(ctx); !errors.Is(err, queueprovider.ErrStorageUpgradeRequired) {
			t.Fatalf("legacy startup did not refuse: %v", err)
		}
		if _, err := store.UpgradeStorage(ctx); err != nil {
			t.Fatal(err)
		}
		providertest.LegacySchemaUpgradesInPlace(t, fixture, "legacy-live", "legacy-done")
	})
}

func TestFinalizeLeaseHoldsNoResourceBudget(t *testing.T) {
	runQueueGate(t, providertest.FinalizeLeaseHoldsNoResourceBudget)
}

func TestFailOnExecutorCommitsAndRollsBackWithTransaction(t *testing.T) {
	runQueueGate(t, providertest.FailOnExecutorCommitsAndRollsBackWithTransaction)
}

func TestDeferFailureIsFencedAndSurvivesLeaseExpiry(t *testing.T) {
	runQueueGate(t, providertest.DeferFailureIsFencedAndSurvivesLeaseExpiry)
}

func TestReleasedFinalizerStaysFinalizer(t *testing.T) {
	runQueueGate(t, providertest.ReleasedFinalizerStaysFinalizer)
}

func TestReleasedOrdinaryLeaseStaysPending(t *testing.T) {
	runQueueGate(t, providertest.ReleasedOrdinaryLeaseStaysPending)
}

func TestFinalizerHonorsExclusiveKeys(t *testing.T) {
	runQueueGate(t, providertest.FinalizerHonorsExclusiveKeys)
}
