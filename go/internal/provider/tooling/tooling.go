package tooling

import (
	"context"

	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
	"github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/jmoiron/sqlx"
)

type Script interface{ SQL() string }

type Backend interface {
	physical.Lowerer
	handle.Operations
	PolicyCapabilityProof(context.Context, *sqlx.DB, [32]byte) (policysql.CapabilityProof, error)
	Open(context.Context, string) (*sqlx.DB, error)
	RenderInitial(physical.PhysicalSchema) (Script, error)
	RenderMigration(migration.ManifestEntry) (Script, error)
	ApplyInitial(context.Context, *sqlx.DB, physical.PhysicalSchema) error
	ApplyMigration(context.Context, *sqlx.DB, migration.Manifest, map[string][]byte) error
	ReadLedger(context.Context, *sqlx.DB) ([]migration.LedgerEntry, error)
	Introspect(context.Context, *sqlx.DB, physical.PhysicalSchema) (physical.PhysicalSchema, error)
}

type Handle struct{ backend Backend }

func New(backend Backend) Handle      { return Handle{backend: backend} }
func (value Handle) Backend() Backend { return value.backend }
