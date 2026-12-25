package postgresql

import (
	"context"
	"errors"
	"net"
	"strings"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/golem"

	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/eleven-am/golem/go/internal/queryplancapture"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"
)

func (*Provider) Kind() golem.Provider { return golem.PostgreSQL }

func (*Provider) CaptureQueryPlan(ctx context.Context, connection *sqlx.Conn, statement string, arguments []any, registry *schema.Registry, aliases queryplancapture.AliasMap) (queryplancapture.Plan, error) {
	return CaptureQueryPlan(ctx, connection, statement, arguments, registry, aliases)
}

func (*Provider) ClassifyProviderFault(err error) providerfault.Kind {
	var failure *pgconn.PgError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "23505":
			return providerfault.UniqueCollision
		case "40001", "40P01", "55P03", "27000":
			return providerfault.Interference
		case "57P01", "57P02", "57P03":
			return providerfault.Unavailable
		}
		if strings.HasPrefix(failure.Code, "08") {
			return providerfault.Unavailable
		}
		return providerfault.None
	}
	var connect *pgconn.ConnectError
	var network net.Error
	if errors.As(err, &connect) && errors.As(err, &network) {
		return providerfault.Unavailable
	}
	return providerfault.None
}
