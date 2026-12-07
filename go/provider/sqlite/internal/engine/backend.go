package sqlite

import (
	"context"
	"errors"
	"fmt"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"

	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/eleven-am/golem/go/internal/queryplancapture"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/jmoiron/sqlx"
	sqlite3 "github.com/ncruces/go-sqlite3"
)

func (*Provider) Kind() golem.Provider { return golem.SQLite }

func (*Provider) CaptureQueryPlan(ctx context.Context, connection *sqlx.Conn, statement string, arguments []any, registry *schema.Registry, aliases queryplancapture.AliasMap) (queryplancapture.Plan, error) {
	return CaptureQueryPlan(ctx, connection, statement, arguments, registry, aliases)
}

func (provider *Provider) QueueStoreAt(database *sqlx.DB, namespace physical.PhysicalName, unmanaged []physical.UnmanagedObject) (queueprovider.Store, error) {
	if namespace != "main" {
		return nil, fmt.Errorf("SQLite queue system namespace is not main")
	}
	return provider.QueueStore(database, unmanaged)
}

func (provider *Provider) EventCoordinatorAtAdmitting(database *sqlx.DB, namespace physical.PhysicalName, unmanaged []physical.UnmanagedObject) (eventprovider.Coordinator, error) {
	if namespace != "main" {
		return nil, fmt.Errorf("SQLite event system namespace is not main")
	}
	return provider.EventCoordinatorAdmitting(database, unmanaged)
}

func (*Provider) ClassifyProviderFault(err error) providerfault.Kind {
	var code sqlite3.ExtendedErrorCode
	if errors.As(err, &code) {
		switch code {
		case sqlite3.CONSTRAINT_PRIMARYKEY, sqlite3.CONSTRAINT_UNIQUE:
			return providerfault.UniqueCollision
		}
		switch code.Code() {
		case sqlite3.BUSY, sqlite3.LOCKED:
			return providerfault.Interference
		}
	}
	return providerfault.None
}
