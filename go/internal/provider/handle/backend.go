package handle

import (
	"context"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
	"github.com/eleven-am/golem/go/internal/migration"

	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
	"github.com/eleven-am/golem/go/internal/queryplancapture"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/jmoiron/sqlx"
)

type Backend interface {
	Operations
	Close() error
	AttachMaintenanceObserver(observe.Observer)
}

type Operations interface {
	Kind() golem.Provider
	VerifiedPoolPolicyCapabilityProof(context.Context, *sqlx.DB, [32]byte, int) (policysql.CapabilityProof, error)
	Verify(context.Context, *sqlx.DB, physical.PhysicalSchema) error
	ReadLedgerForSchema(context.Context, *sqlx.DB, physical.SystemSchema) ([]migration.LedgerEntry, error)
	ReadDataIncarnation(context.Context, *sqlx.DB, physical.SystemSchema) (golem.DataIncarnation, error)
	QueueStoreAt(*sqlx.DB, physical.PhysicalName, []physical.UnmanagedObject) (queueprovider.Store, error)
	EventCoordinatorAtAdmitting(*sqlx.DB, physical.PhysicalName, []physical.UnmanagedObject) (eventprovider.Coordinator, error)
	CaptureQueryPlan(context.Context, *sqlx.Conn, string, []any, *schema.Registry, queryplancapture.AliasMap) (queryplancapture.Plan, error)
	ClassifyProviderFault(error) providerfault.Kind
}
