package runtime

import (
	"context"
	"errors"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	"github.com/jmoiron/sqlx"
)

type sqliteImmediateMutation struct {
	connection    *sqlx.Conn
	binding       *executionBinding
	releaseWriter func()
}

func (mutation *sqliteImmediateMutation) commit(ctx context.Context, faults providerfault.Classifier) error {
	if err := commitSQLiteImmediate(ctx, mutation.connection, nil, faults); err != nil {
		return err
	}
	mutation.releaseWriter()
	return nil
}

func (mutation *sqliteImmediateMutation) rollback(ctx context.Context) error {
	defer mutation.releaseWriter()
	rollbackErr := execMutationCleanup(ctx, mutation.connection, "ROLLBACK")
	return errors.Join(rollbackErr, mutation.connection.Close())
}
