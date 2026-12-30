package pipeline

import (
	"strings"
	"testing"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestFreshGeneratedAppWaitsForDurableEventDelivery(t *testing.T) {
	runGeneratedDTOConsumerWithProviders(t, "objecttypes", func(string) string {
		schema := strings.Replace(enumKeyEventSchema, "golem.Providers(schema, golem.SQLite)",
			"golem.Providers(schema, golem.SQLite, golem.PostgreSQL)", 1)
		return strings.ReplaceAll(schema, "§", "`")
	}, deliveryWaitConsumer, compilerir.SQLite, compilerir.PostgreSQL)
}

const deliveryWaitConsumer = `package acceptance_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/provider"
	"github.com/eleven-am/golem/go/provider/postgresql"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestDurableEventDeliveryWithoutSubscribers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	open := func() (*app.App[string], *provider.Database) {
		t.Helper()
		dsn := os.Getenv("GOLEM_OBJECT_DB")
		var db *provider.Database
		var err error
		switch os.Getenv("GOLEM_OBJECT_PROVIDER") {
		case "sqlite":
			db, err = sqlite.Open(ctx, sqlite.Config{DataSourceName: dsn})
		case "postgresql":
			db, err = postgresql.Open(ctx, postgresql.Config{DataSourceName: dsn})
		default:
			t.Fatal("expected SQLite or PostgreSQL")
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		transport, err := events.NewMemoryTransport(events.MemoryLimits{})
		if err != nil {
			t.Fatal(err)
		}
		application, err := app.Open(ctx, app.Config[string]{
			Database:            db,
			EventTransport:      transport,
			ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
			ResolvePrincipal:    func(context.Context, string) (app.Actor, error) { return app.Actor{}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		return application, db
	}
	application, db := open()
	if err := application.WaitForEventDelivery(ctx); err != nil {
		t.Fatalf("empty outbox wait: %v", err)
	}

	owner := golem.UUID{15: 1}
	kind := app.CapabilityRead
	pool := db.UnsafeSQLX()
	insert := pool.Rebind("INSERT INTO capabilities (owner_id, kind, state) VALUES (?, ?, ?)")
	if _, err := pool.ExecContext(ctx, insert, owner.String(), string(kind), "before"); err != nil {
		t.Fatal(err)
	}

	caller, err := application.ForPrincipal(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	columns := app.Capabilities
	if _, err := caller.Capabilities.Update(ctx, columns.OwnerID_Kind.Value(owner, kind),
		columns.Update(columns.State.Set("after"))); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	application, db = open()
	pool = db.UnsafeSQLX()
	deliveryTable := "main._golem_outbox_delivery"
	if db.Provider() == golem.PostgreSQL {
		deliveryTable = "_golem._golem_outbox_delivery"
	}
	assertStatus := func(want events.DeliveryStatus) {
		t.Helper()
		var states []events.DeliveryStatus
		if err := pool.SelectContext(ctx, &states, "SELECT status FROM "+deliveryTable); err != nil {
			t.Fatal(err)
		}
		if len(states) != 1 || states[0] != want {
			t.Fatalf("persisted delivery statuses = %v, want [%s]", states, want)
		}
	}
	assertStatus(events.DeliveryPending)
	deadline, stopDeadline := context.WithTimeout(ctx, 200*time.Millisecond)
	err = application.WaitForEventDelivery(deadline)
	stopDeadline()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pending write after reopen: got %v, want DeadlineExceeded", err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if err := application.WaitForEventDelivery(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: got %v, want Canceled", err)
	}

	publisherCtx, stopPublisher := context.WithCancel(ctx)
	publisher := make(chan error, 1)
	go func() { publisher <- application.RunEventPublisher(publisherCtx) }()
	defer stopPublisher()
	stopAndWait := func() {
		t.Helper()
		stopPublisher()
		select {
		case err := <-publisher:
			if err != nil {
				t.Errorf("publisher: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("publisher did not stop")
		}
	}
	// Never open a subscription. Success depends on publisher acknowledgement.
	if err := application.WaitForEventDelivery(ctx); err != nil {
		t.Fatalf("wait on acknowledged delivery: %v", err)
	}
	stopAndWait()
	assertStatus(events.DeliveryDelivered)
	policy, err := events.NewRetentionPolicy(time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	retained, err := application.EventOperator().RunRetention(ctx, policy)
	if err != nil || retained.Causations() != 1 {
		t.Fatalf("retention after acknowledgement: %+v, %v", retained, err)
	}
	if err := application.WaitForEventDelivery(ctx); err != nil {
		t.Fatalf("wait after retention: %v", err)
	}

	caller, err = application.ForPrincipal(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := caller.Capabilities.Update(ctx, columns.OwnerID_Kind.Value(owner, kind),
		columns.Update(columns.State.Set("blocked"))); err != nil {
		t.Fatal(err)
	}
	// Seed a durable publisher failure to exercise the terminal snapshot states.
	const failureCode = "test-publish-blocked"
	block := pool.Rebind("UPDATE " + deliveryTable + " SET status='blocked', blocked_at=updated_at, last_failure_code=? WHERE status='pending'")
	result, err := pool.ExecContext(ctx, block, failureCode)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		t.Fatalf("seed blocked delivery: affected %d rows, error %v", rows, err)
	}
	var blocked *events.DeliveryWaitError
	if err := application.WaitForEventDelivery(ctx); !errors.As(err, &blocked) ||
		blocked.CausationID == (golem.CausationID{}) || blocked.Status != events.DeliveryBlocked || blocked.FailureCode != failureCode {
		t.Fatalf("wait on blocked delivery: %v", err)
	}
	if err := application.EventOperator().Retire(ctx, blocked.CausationID); err != nil {
		t.Fatal(err)
	}
	var retired *events.DeliveryWaitError
	if err := application.WaitForEventDelivery(ctx); !errors.As(err, &retired) ||
		retired.CausationID != blocked.CausationID || retired.Status != events.DeliveryRetired || retired.FailureCode != failureCode {
		t.Fatalf("wait on retired delivery: %v", err)
	}
}
`
