package sqlite

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
	"github.com/eleven-am/golem/go/internal/physical"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/jmoiron/sqlx"
	sqlite3 "github.com/ncruces/go-sqlite3"
)

func TestSQLiteWriterContentionBaseline(t *testing.T) {
	fixture := newQueueFixture(t)
	database := fixture.Database
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	for _, object := range []physical.SystemObject{physical.OutboxSystemObjectV1(), physical.OutboxDeliverySystemObjectV1()} {
		table, err := renderSystemObject(object)
		if err != nil {
			t.Fatal(err)
		}
		indexes, err := renderSystemIndexes(object)
		if err != nil {
			t.Fatal(err)
		}
		for _, ddl := range append([]string{table}, indexes...) {
			if _, err := database.ExecContext(ctx, ddl); err != nil {
				t.Fatal(err)
			}
		}
	}
	seedDeliveredCausations(t, database, 1, time.Now().Add(-time.Hour).UnixMicro())
	const jobType = "writer-probe"
	if _, err := fixture.Store.Enqueue(ctx, nil, queueprovider.EnqueueRequest{
		ID: jobType, Type: jobType, Payload: []byte("{}"), MaxAttempts: 1,
	}); err != nil {
		t.Fatal(err)
	}
	provider := New()
	coordinator, err := provider.EventCoordinator(database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "CREATE TABLE writer_probe (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}

	var path string
	if err := database.GetContext(ctx, &path, "SELECT file FROM pragma_database_list WHERE name = 'main'"); err != nil {
		t.Fatal(err)
	}
	reader, err := sqlx.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	if err := reader.PingContext(ctx); err != nil {
		t.Fatal(err)
	}

	var busyTimeout int
	if err := database.GetContext(ctx, &busyTimeout, "PRAGMA busy_timeout"); err != nil {
		t.Fatal(err)
	}
	var sqliteVersion string
	if err := database.GetContext(ctx, &sqliteVersion, "SELECT sqlite_version()"); err != nil {
		t.Fatal(err)
	}
	t.Logf("SQLite %s shared provider pool width=%d busy_timeout=%dms", sqliteVersion, database.Stats().MaxOpenConnections, busyTimeout)

	// Hold an ordinary provider write transaction while its peers contend.
	holder, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := holder.ExecContext(ctx, "INSERT INTO writer_probe VALUES (0)"); err != nil {
		t.Fatal(err)
	}

	write := func(ctx context.Context, id int) error {
		tx, err := database.BeginTxx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "INSERT INTO writer_probe VALUES (?)", id); err != nil {
			return err
		}
		return tx.Commit()
	}
	work := []struct {
		name string
		run  func(context.Context) error
	}{
		{"account-1", func(ctx context.Context) error { return write(ctx, 1) }},
		{"account-2", func(ctx context.Context) error { return write(ctx, 2) }},
		{"account-3", func(ctx context.Context) error { return write(ctx, 3) }},
		{"queue-claim", func(ctx context.Context) error {
			claimed, err := fixture.Store.Claim(ctx, queueprovider.ClaimOptions{
				Types: []string{jobType}, Limit: 1, LeaseDuration: time.Minute,
			})
			if err == nil && (len(claimed) != 1 || claimed[0].ID != jobType) {
				return fmt.Errorf("queue claim did not lease %s", jobType)
			}
			return err
		}},
		{"outbox-retention", func(ctx context.Context) error {
			retained, err := coordinator.RunRetention(ctx, eventprovider.RetentionPolicy{
				OlderThan: time.Now(), MaxRows: 2,
			})
			if err == nil && (retained.Causations != 1 || retained.Facts != 2) {
				return fmt.Errorf("outbox retention removed %+v, want one causation and two facts", retained)
			}
			return err
		}},
	}

	cancelCtx, cancelWriter := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancelWriter()
	started := time.Now()
	err = write(cancelCtx, 4)
	t.Logf("deadline-bound writer elapsed=%s result=%v context=%v", time.Since(started), err, cancelCtx.Err())
	if !errors.Is(err, context.DeadlineExceeded) &&
		!(errors.Is(err, sqlite3.BUSY) && errors.Is(cancelCtx.Err(), context.DeadlineExceeded)) {
		t.Fatalf("deadline-bound writer returned %v, want deadline or SQLite busy at deadline", err)
	}

	type outcome struct {
		name    string
		elapsed time.Duration
		err     error
	}
	baselineStart := time.Now()
	statsBefore := database.Stats()
	entered := make(chan struct{}, len(work))
	results := make(chan outcome, len(work))
	for _, operation := range work {
		go func() {
			start := time.Now()
			entered <- struct{}{}
			err := operation.run(ctx)
			results <- outcome{operation.name, time.Since(start), err}
		}()
	}

	// Wait for every contender to start. Keep the holder uncommitted
	// until the contenders return so the failure requires no timed release.
	for range work {
		<-entered
	}

	readCtx, cancelRead := context.WithTimeout(ctx, time.Second)
	defer cancelRead()
	started = time.Now()
	var rows int
	err = reader.GetContext(readCtx, &rows, "SELECT count(*) FROM writer_probe")
	t.Logf("independent reader elapsed=%s visible_rows=%d result=%v", time.Since(started), rows, err)
	if err != nil || rows != 0 {
		t.Errorf("concurrent read = (%d, %v), want committed snapshot (0, nil)", rows, err)
	}
	for range work {
		result := <-results
		fault := provider.ClassifyProviderFault(result.err)
		t.Logf("%s elapsed=%s provider_fault=%v result=%v", result.name, result.elapsed, fault, result.err)
		if !errors.Is(result.err, sqlite3.BUSY) || fault != providerfault.Interference {
			t.Errorf("%s returned %v (provider fault %v), want classified SQLite busy", result.name, result.err, fault)
		}
	}
	statsAfter := database.Stats()
	t.Logf("held writer finished contenders=%d elapsed=%s pool_wait_count=%d pool_wait_duration=%s",
		len(work), time.Since(baselineStart), statsAfter.WaitCount-statsBefore.WaitCount,
		statsAfter.WaitDuration-statsBefore.WaitDuration)

	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	recoveryStart := time.Now()
	for _, operation := range work {
		if err := operation.run(ctx); err != nil {
			t.Errorf("%s after release: %v", operation.name, err)
		}
	}
	t.Logf("released writer completed operations=%d elapsed=%s", len(work), time.Since(recoveryStart))
	if err := reader.GetContext(ctx, &rows, "SELECT count(*) FROM writer_probe"); err != nil || rows != 4 {
		t.Fatalf("recovered row count = (%d, %v), want (4, nil)", rows, err)
	}
}
