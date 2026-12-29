package pipeline

import (
	"strings"
	"testing"
)

func TestFreshGeneratedAppWaitsForDurableEventDelivery(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(enumKeyEventSchema, "§", "`")
	}, deliveryWaitConsumer)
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
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestDurableEventDeliveryWithoutSubscribers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	open := func() (*app.App[string], func() error) {
		t.Helper()
		db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
		if err != nil { t.Fatal(err) }
		transport, err := events.NewMemoryTransport(events.MemoryLimits{})
		if err != nil { t.Fatal(err) }
		application, err := app.Open(ctx, app.Config[string]{
			Database: db,
			EventTransport: transport,
			ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
			ResolvePrincipal: func(context.Context, string) (app.Actor, error) { return app.Actor{}, nil },
		})
		if err != nil { t.Fatal(err) }
		return application, db.Close
	}
	application, closeDB := open()
	if err := application.WaitForEventDelivery(ctx); err != nil {
		t.Fatalf("empty outbox wait: %v", err)
	}

	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil { t.Fatal(err) }
	owner := golem.UUID{15: 1}
	kind := app.CapabilityRead
	if _, err := db.UnsafeSQLX().ExecContext(ctx,
		"INSERT INTO capabilities (owner_id, kind, state) VALUES (?, ?, ?)", owner.String(), string(kind), "before"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil { t.Fatal(err) }

	caller, err := application.ForPrincipal(ctx, "reader")
	if err != nil { t.Fatal(err) }
	columns := app.Capabilities
	if _, err := caller.Capabilities.Update(ctx, columns.OwnerID_Kind.Value(owner, kind),
		columns.Update(columns.State.Set("after"))); err != nil {
		t.Fatal(err)
	}
	if err := closeDB(); err != nil { t.Fatal(err) }

	application, closeDB = open()
	defer closeDB()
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
	defer func() {
		stopPublisher()
		select {
		case err := <-publisher:
			if err != nil { t.Errorf("publisher: %v", err) }
		case <-time.After(5*time.Second):
			t.Error("publisher did not stop")
		}
	}()
	// Never open a subscription. Success depends on publisher acknowledgement.
	if err := application.WaitForEventDelivery(ctx); err != nil {
		t.Fatalf("wait on acknowledged delivery: %v", err)
	}
	policy, err := events.NewRetentionPolicy(time.Now().Add(time.Hour), 10)
	if err != nil { t.Fatal(err) }
	retained, err := application.EventOperator().RunRetention(ctx, policy)
	if err != nil || retained.Causations() != 1 {
		t.Fatalf("retention after acknowledgement: %+v, %v", retained, err)
	}
	if err := application.WaitForEventDelivery(ctx); err != nil {
		t.Fatalf("wait after retention: %v", err)
	}
}
`
