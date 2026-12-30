package postgresql

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/provider/postgreslock"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
	"github.com/jmoiron/sqlx"
)

func TestSemanticMigrationAdmissionPrecedesSerializableSnapshot(t *testing.T) {
	dsn := testenv.DisposablePostgreSQL(t, testenv.PostgreSQLDSNVariable)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	database, err := sqlx.ConnectContext(ctx, "pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if _, err := database.ExecContext(ctx, `CREATE TABLE admission_sentinel (generation integer NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO admission_sentinel VALUES (1)`); err != nil {
		t.Fatal(err)
	}

	key := postgreslock.MigrationKey("semantic_migration_admission")
	migration, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer migration.Rollback()
	if _, err := migration.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock($1)`, key); err != nil {
		t.Fatal(err)
	}
	if _, err := migration.ExecContext(ctx, `UPDATE admission_sentinel SET generation = 2`); err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		generation int
		isolation  string
		err        error
	}
	startWriter := func(writerCtx context.Context) <-chan outcome {
		result := make(chan outcome, 1)
		go func() {
			read := func() (observed outcome) {
				tx, release, err := postgreslock.BeginWriter(writerCtx, database, key, &sql.TxOptions{Isolation: sql.LevelSerializable})
				if err != nil {
					observed.err = err
					return observed
				}
				defer release()
				observed.err = tx.QueryRowContext(writerCtx, `SELECT generation, current_setting('transaction_isolation') FROM admission_sentinel`).
					Scan(&observed.generation, &observed.isolation)
				if observed.err == nil {
					observed.err = tx.Commit()
				}
				return observed
			}
			result <- read()
		}()
		return result
	}
	await := func(result <-chan outcome) outcome {
		t.Helper()
		select {
		case observed := <-result:
			return observed
		case <-ctx.Done():
			t.Fatal("writer did not finish:", ctx.Err())
			return outcome{}
		}
	}

	cancelledCtx, cancelWriter := context.WithCancel(ctx)
	defer cancelWriter()
	cancelled := startWriter(cancelledCtx)
	waitForMigrationAdvisoryLocks(t, ctx, database, key, 1, 1)
	cancelWriter()
	if observed := await(cancelled); !errors.Is(observed.err, context.Canceled) {
		t.Fatalf("cancelled writer = %+v, want context cancellation", observed)
	}
	waitForMigrationAdvisoryLocks(t, ctx, database, key, 1, 0)

	writer := startWriter(ctx)
	waitForMigrationAdvisoryLocks(t, ctx, database, key, 1, 1)
	select {
	case observed := <-writer:
		t.Fatalf("writer passed admission before migration commit: %+v", observed)
	default:
	}
	if err := migration.Commit(); err != nil {
		t.Fatal(err)
	}
	if observed := await(writer); observed.err != nil || observed.generation != 2 || observed.isolation != "serializable" {
		t.Fatalf("writer observed %+v, want committed generation 2 at Serializable isolation", observed)
	}
	waitForMigrationAdvisoryLocks(t, ctx, database, key, 0, 0)
}

func waitForMigrationAdvisoryLocks(t *testing.T, ctx context.Context, database *sqlx.DB, key int64, wantGranted, wantWaiting int) {
	t.Helper()
	const query = `
		SELECT count(*) FILTER (WHERE granted), count(*) FILTER (WHERE NOT granted)
		FROM pg_catalog.pg_locks
		WHERE locktype = 'advisory'
		  AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
		  AND classid::bigint = $1 AND objid::bigint = $2 AND objsubid = 1`
	high, low := int64(uint64(key)>>32), int64(uint32(key))
	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var granted, waiting int
		if err := database.QueryRowContext(timeout, query, high, low).Scan(&granted, &waiting); err != nil {
			t.Fatal(err)
		}
		if granted == wantGranted && waiting == wantWaiting {
			return
		}
		select {
		case <-tick.C:
		case <-timeout.Done():
			t.Fatalf("advisory locks granted=%d waiting=%d, want granted=%d waiting=%d", granted, waiting, wantGranted, wantWaiting)
		}
	}
}
