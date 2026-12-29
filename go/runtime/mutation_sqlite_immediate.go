package runtime

import (
	"context"
	"database/sql"
	"database/sql/driver"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	"github.com/jmoiron/sqlx"
)

type sqliteImmediateMutation struct {
	connection    *sqlx.Conn
	binding       *executionBinding
	releaseWriter func()
	finished      bool
}

func (mutation *sqliteImmediateMutation) commit(ctx context.Context, faults providerfault.Classifier) error {
	if mutation.finished {
		return sql.ErrTxDone
	}
	mutation.finished = true
	defer mutation.releaseWriter()
	err := commitSQLiteImmediate(ctx, mutation.connection, nil, faults)
	if err != nil {
		mutation.discardConnection()
	}
	return err
}

func (mutation *sqliteImmediateMutation) rollback(ctx context.Context) error {
	if mutation.finished {
		return nil
	}
	mutation.finished = true
	defer mutation.releaseWriter()
	rollbackErr := execMutationCleanup(ctx, mutation.connection, "ROLLBACK")
	if rollbackErr != nil {
		mutation.discardConnection()
		return rollbackErr
	}
	return mutation.connection.Close()
}

func (mutation *sqliteImmediateMutation) discardConnection() {
	_ = mutation.connection.Raw(func(any) error { return driver.ErrBadConn })
	_ = mutation.connection.Close()
}
