package postgreslock

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
)

const migrationLockTimeout = 5 * time.Second

// MigrationKey is shared by the migration's exclusive transaction lock and
// the generation-aware writer's shared session lock.
func MigrationKey(namespace string) int64 {
	hash := sha256.Sum256([]byte("golem:postgresql:migration-lock:v1\x00" + namespace))
	return int64(binary.BigEndian.Uint64(hash[:8]))
}

// BeginWriter locks the session before BEGIN, so even a Serializable
// transaction takes its first snapshot after any preceding migration commits.
func BeginWriter(ctx context.Context, database *sqlx.DB, key int64, options *sql.TxOptions) (*sqlx.Tx, func(), error) {
	admission, cancel := context.WithTimeout(ctx, migrationLockTimeout)
	defer cancel()
	connection, err := database.Connx(admission)
	if err != nil {
		return nil, nil, fmt.Errorf("postgresql migration writer checkout: %w", err)
	}

	if _, err := connection.ExecContext(admission, "SELECT pg_catalog.pg_advisory_lock_shared($1)", key); err != nil {
		discard(connection)
		_ = connection.Close()
		if admission.Err() != nil {
			err = admission.Err()
		}
		return nil, nil, fmt.Errorf("postgresql migration writer admission: %w", err)
	}

	unlock := func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), migrationLockTimeout)
		defer cancel()
		defer connection.Close()
		var unlocked bool
		if err := connection.GetContext(cleanup, &unlocked, "SELECT pg_catalog.pg_advisory_unlock_shared($1)", key); err != nil || !unlocked {
			discard(connection)
		}
	}
	transaction, err := connection.BeginTxx(ctx, options)
	if err != nil {
		unlock()
		return nil, nil, fmt.Errorf("postgresql migration writer begin: %w", err)
	}
	return transaction, sync.OnceFunc(func() {
		_ = transaction.Rollback()
		unlock()
	}), nil
}

func discard(connection *sqlx.Conn) {
	_ = connection.Raw(func(any) error { return driver.ErrBadConn })
}
