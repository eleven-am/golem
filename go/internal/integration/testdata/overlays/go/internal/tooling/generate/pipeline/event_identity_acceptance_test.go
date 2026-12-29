package pipeline

import (
	"strings"
	"testing"
)

func TestFreshGeneratedEventPreservesEnumPrimaryKey(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(enumKeyEventSchema, "§", "`")
	}, enumKeyEventConsumer)
}

func TestFreshRenamedEventDeliversThroughGeneratedCaller(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		schema := strings.Replace(enumKeyEventSchema, "golem.Subscriptions[Capability]()", `golem.Subscriptions[Capability](golem.EventPayloadName[Capability]("CapabilityChange"))`, 1)
		schema = strings.Replace(schema, "golem.Model[Capability](schema)", "golem.Model[Capability](schema)\n\tgolem.Model[CapabilityEvent](schema)", 1)
		return strings.ReplaceAll(schema+collisionEventModel, "§", "`")
	}, strings.Replace(enumKeyEventConsumer, "identity := event.ID()", "var _ app.CapabilityChange = event\n\tidentity := event.ID()", 1))
}

const collisionEventModel = `
type CapabilityEvent struct {
	_ struct{} §golem:"model;id=events.CapabilityEvent;table=capability_events"§
	ID golem.UUID §db:"id" golem:"pk"§
}

func (CapabilityEvent) GolemModel() golem.ModelSpec[CapabilityEvent] {
	return golem.DefineModel(golem.GraphQL[CapabilityEvent](golem.GraphQLPlural("capabilityEntries")))
}

func (CapabilityEvent) DefinePolicy(rules *golem.Rules[CapabilityEvent], _ Actor) {
	rules.CanRead(golem.All[CapabilityEvent]())
}
`

const enumKeyEventSchema = `package app

import "github.com/eleven-am/golem/go/golem"

type Actor struct{}

type component1 string

const (
	CapabilityRead  component1 = "calendarRead"
	CapabilityWrite component1 = "calendarWrite"
)

func (component1) GolemEnum() golem.EnumSpec[component1] {
	return golem.DefineEnum(
		golem.EnumValue(CapabilityRead, golem.GraphQLValue("CALENDAR_READ")),
		golem.EnumValue(CapabilityWrite, golem.GraphQLValue("CALENDAR_WRITE")),
	)
}

type Capability struct {
	_       struct{}       §golem:"model;id=events.Capability;table=capabilities"§
	_       struct{}       §golem:"primary=pk_capabilities(owner_id,kind)"§
	OwnerID golem.UUID     §db:"owner_id" golem:"immutable"§
	Kind    component1 §db:"kind" golem:"immutable"§
	State   string         §db:"state"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "enum_key_events")
	golem.WithoutGraphQL(schema)
	golem.Actor[Actor](schema)
	golem.Model[Capability](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Capability) GolemModel() golem.ModelSpec[Capability] {
	return golem.DefineModel(golem.Subscriptions[Capability]())
}

func (Capability) DefinePolicy(rules *golem.Rules[Capability], _ Actor) {
	rules.CanRead(golem.All[Capability]())
	rules.CanUpdate(golem.All[Capability]())
}
`

const enumKeyEventConsumer = `package acceptance_test

import (
	"context"
	"os"
	"testing"
	"time"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestUpdatedEventHasTypedEnumIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	database, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	owner := golem.UUID{15: 1}
	kind := app.CapabilityRead
	if _, err := database.UnsafeSQLX().ExecContext(ctx,
		"INSERT INTO capabilities (owner_id, kind, state) VALUES (?, ?, ?)", owner.String(), string(kind), "before"); err != nil {
		t.Fatal(err)
	}
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil {
		t.Fatal(err)
	}
	application, err := app.Open(ctx, app.Config[string]{
		Database: database,
		EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(context.Context, string) (app.Actor, error) { return app.Actor{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	caller, err := application.ForPrincipal(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := caller.Capabilities.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	publisherCtx, stopPublisher := context.WithCancel(ctx)
	publisher := make(chan error, 1)
	go func() { publisher <- application.RunEventPublisher(publisherCtx) }()
	defer func() {
		stopPublisher()
		select {
		case err := <-publisher:
			if err != nil {
				t.Errorf("publisher: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("publisher did not stop")
		}
	}()

	bindings := app.Capabilities
	if _, err := caller.Capabilities.Update(ctx, bindings.OwnerID_Kind.Value(owner, kind),
		bindings.Update(bindings.State.Set("after"))); err != nil {
		t.Fatal(err)
	}
	event, err := stream.Recv(ctx)
	if err != nil {
		t.Fatalf("receive updated capability: %v", err)
	}
	if action := event.Metadata().Action(); action != golem.EventUpdated {
		t.Fatalf("event action = %v, want %v", action, golem.EventUpdated)
	}
	identity := event.ID()
	deliveredKind := identity.Kind()
	if identity.OwnerID() != owner || deliveredKind != kind {
		t.Fatalf("event identity = (%v, %q), want (%v, %q)", identity.OwnerID(), deliveredKind, owner, kind)
	}
}
`
