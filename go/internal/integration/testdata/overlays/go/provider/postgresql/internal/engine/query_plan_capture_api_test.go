package postgresql_test

import (
	"context"

	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/eleven-am/golem/go/internal/queryplancapture"
	postgresprovider "github.com/eleven-am/golem/go/provider/postgresql/internal/engine"
	"github.com/jmoiron/sqlx"
)

func compilePostgreSQLQueryPlanCaptureBoundary() {
	var capture func(context.Context, *sqlx.Conn, string, []any, *schema.Registry, queryplancapture.AliasMap) (queryplancapture.Plan, error)
	capture = postgresprovider.CaptureQueryPlan
	_ = capture
}
