package testproviders

import (
	"context"
	"database/sql"

	"github.com/eleven-am/golem/go/golem"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/eleven-am/golem/go/internal/provider/tooling"
	postgresqltooling "github.com/eleven-am/golem/go/provider/postgresql/tooling"
	sqlitetooling "github.com/eleven-am/golem/go/provider/sqlite/tooling"
	"github.com/jmoiron/sqlx"
	sqlitedriver "github.com/ncruces/go-sqlite3/driver"
)

type sqliteBackend interface {
	tooling.Backend
	WalkRestoreFacts(context.Context, *sqlx.DB, physical.SystemSchema, func(eventprovider.Lease) error) error
	OpenRestoreArchive(context.Context, string) (*sqlx.DB, error)
}

func SQLite() sqliteBackend       { return tooling.Handle(sqlitetooling.New()).Backend().(sqliteBackend) }
func PostgreSQL() tooling.Backend { return tooling.Handle(postgresqltooling.New()).Backend() }

func Adopt(database *sqlx.DB, metadata handle.Metadata) *handle.Database {
	var backend handle.Operations
	switch metadata.Provider {
	case golem.SQLite:
		backend = SQLite()
	case golem.PostgreSQL:
		backend = PostgreSQL()
	}
	return handle.AdoptUnverifiedForTest(database, metadata, backend)
}

func OpenSQLiteConnection(dsn string) (*sql.DB, error) { return sqlitedriver.Open(dsn, nil) }
