package postgresql

import (
	"context"

	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/provider/tooling"
	"github.com/jmoiron/sqlx"
)

type toolkit struct{ *Provider }

func NewTooling() tooling.Backend { return toolkit{Provider: New()} }

func (value toolkit) Open(ctx context.Context, dsn string) (*sqlx.DB, error) {
	database, _, err := value.Provider.Open(ctx, dsn)
	return database, err
}

func (value toolkit) RenderInitial(schema physical.PhysicalSchema) (tooling.Script, error) {
	return value.Provider.RenderInitial(schema)
}

func (value toolkit) RenderMigration(entry migration.ManifestEntry) (tooling.Script, error) {
	return value.Provider.RenderMigration(entry)
}
