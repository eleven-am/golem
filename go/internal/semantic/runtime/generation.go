package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/provider/postgreslock"
	"github.com/jmoiron/sqlx"
)

// StaleGenerationCode identifies a reviewed generation that must reopen.
const StaleGenerationCode = "P9_SEMANTIC_GENERATION"

// StaleGenerationMessage tells the operator how to recover.
const StaleGenerationMessage = "migration generation changed; reopen the application"

// ErrStaleGeneration means the reviewed migration generation no longer matches.
var ErrStaleGeneration = errors.New(StaleGenerationCode + ": " + StaleGenerationMessage)

func (manager *Manager) generationMatchesSQL(position int) string {
	ledger := manager.quote(manager.schema.System.Namespace.Name) + "." + manager.quote("_golem_migrations")
	return "(SELECT COUNT(*)=1 AND COALESCE(MIN(head.chain_hash)=" + manager.placeholder(position) +
		",FALSE) FROM " + ledger + " AS head WHERE NOT EXISTS (SELECT 1 FROM " + ledger +
		" AS child WHERE child.parent_chain_hash=head.chain_hash))"
}

func (manager *Manager) requireGeneration(ctx context.Context, executor sqlx.ExecerContext) error {
	if manager.reviewedGeneration == "" {
		return nil
	}
	queryer, ok := executor.(sqlx.QueryerContext)
	if !ok {
		return fmt.Errorf("P9_SEMANTIC_GENERATION: transaction query executor is required")
	}
	return manager.checkGeneration(ctx, queryer)
}

// GenerationParameters reserves the shared query budget for the generation bind.
func (manager *Manager) GenerationParameters() int {
	if manager != nil && manager.reviewedGeneration != "" {
		return 1
	}
	return 0
}

func (manager *Manager) checkGeneration(ctx context.Context, queryer sqlx.QueryerContext) error {
	if manager.reviewedGeneration == "" {
		return nil
	}
	var current bool
	query := "SELECT " + manager.generationMatchesSQL(1)
	if err := sqlx.GetContext(ctx, queryer, &current, query, manager.reviewedGeneration); err != nil {
		return fmt.Errorf("P9_SEMANTIC_GENERATION: read migration generation: %w", err)
	}
	if !current {
		return ErrStaleGeneration
	}
	return nil
}

func (manager *Manager) execStateWrite(ctx context.Context, statement string, arguments ...any) error {
	if manager.reviewedGeneration == "" {
		_, err := manager.database.ExecContext(ctx, statement, arguments...)
		return err
	}
	transaction, release, err := manager.beginStateWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := manager.requireGeneration(ctx, transaction); err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, statement, arguments...); err != nil {
		return err
	}
	return transaction.Commit()
}

// PostgreSQLWriter returns the shared migration-admitted transaction opener
// for a reviewed PostgreSQL application, including an index-free generation.
func (manager *Manager) PostgreSQLWriter() func(context.Context, *sql.TxOptions) (*sqlx.Tx, func(), error) {
	if manager == nil || manager.provider != ir.PostgreSQL || manager.reviewedGeneration == "" {
		return nil
	}
	return manager.beginPostgreSQLWrite
}

// SQLiteWriteGeneration returns the generation check used after BEGIN IMMEDIATE.
func (manager *Manager) SQLiteWriteGeneration() func(context.Context, sqlx.QueryerContext) error {
	if manager == nil || manager.provider != ir.SQLite || manager.reviewedGeneration == "" {
		return nil
	}
	return manager.checkGeneration
}

func (manager *Manager) beginPostgreSQLWrite(ctx context.Context, options *sql.TxOptions) (*sqlx.Tx, func(), error) {
	key := postgreslock.MigrationKey(string(manager.schema.Namespace.Name))
	transaction, release, err := postgreslock.BeginWriter(ctx, manager.database, key, options)
	if err != nil {
		return nil, nil, err
	}
	if err := manager.checkGeneration(ctx, transaction); err != nil {
		release()
		return nil, nil, err
	}
	return transaction, release, nil
}

// beginStateWrite owns standalone state writes. Ambient mutation marks already
// use the caller's transaction and must not reacquire its writer admission.
func (manager *Manager) beginStateWrite(ctx context.Context) (*sqlx.Tx, func(), error) {
	if opener := manager.PostgreSQLWriter(); opener != nil {
		return opener(ctx, nil)
	}
	if manager.acquireWriter == nil {
		transaction, err := manager.database.BeginTxx(ctx, nil)
		if err != nil {
			return nil, nil, err
		}
		return transaction, func() { _ = transaction.Rollback() }, nil
	}
	release, err := manager.acquireWriter(ctx)
	if err != nil {
		return nil, nil, err
	}
	connection, err := manager.database.Connx(ctx)
	if err != nil {
		release()
		return nil, nil, err
	}
	transaction, err := connection.BeginTxx(ctx, nil)
	if err != nil {
		_ = connection.Close()
		release()
		return nil, nil, err
	}
	return transaction, func() {
		_ = transaction.Rollback()
		_ = connection.Close()
		release()
	}, nil
}

// Preserve the explicit reopen signal without changing existing provider diagnostics.
func semanticWriteError(err error, message string) error {
	if errors.Is(err, ErrStaleGeneration) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%s", message)
}
