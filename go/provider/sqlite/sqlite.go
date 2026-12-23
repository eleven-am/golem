// Package sqlite opens the verified SQLite database profile required by Golem.
package sqlite

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/provider"
	internalsqlite "github.com/eleven-am/golem/go/provider/sqlite/internal/engine"
	providerhandle "github.com/eleven-am/golem/go/provider/sqlite/internal/handle"
)

// Config configures Open, OpenNetworkFilesystem and OpenNetworkFilesystemWAL.
type Config struct {
	// DataSourceName is the SQLite database to open, as a file path or a
	// file: URI such as "file:/data/application.sqlite". It is required.
	// The provider owns journal_mode, locking_mode, synchronous, foreign_keys,
	// busy_timeout and _txlock, so a name that sets any of them is refused, as
	// are fragments, read-only and immutable databases and private :memory:
	// databases. Only Open accepts a shared named in-memory database
	// ("file:name?mode=memory&cache=shared").
	DataSourceName string
}

// Open creates a verified SQLite handle and registers every deterministic SQL
// function required by Golem-owned schema objects. Every connection that writes
// a Golem database must be opened through this package, including connections
// in another service and raw SQL writers.
//
// Open is the default profile, for a database on a local disk. It enforces and
// verifies write-ahead logging (journal_mode=WAL), synchronous=FULL, foreign
// keys, a 5-second busy timeout and immediate transactions on a pool of four
// connections, so reads in the process run concurrently and other local
// processes may open the same file. Use OpenNetworkFilesystem or
// OpenNetworkFilesystemWAL for a database on a network filesystem. Open fails
// with provider.CodeConfig when ctx is nil or DataSourceName is empty, and
// with provider.CodeOpen when the name is refused or the database cannot be
// opened and verified.
func Open(ctx context.Context, config Config) (*provider.Database, error) {
	database, err := providerhandle.OpenSQLite(ctx, config.DataSourceName)
	if err != nil {
		return nil, err
	}
	return (*provider.Database)(database), nil
}

// OpenNetworkFilesystem creates a verified SQLite handle for a database placed
// deliberately on a network filesystem. It enforces rollback journaling and a
// single connection; Open remains the WAL-backed local-filesystem default.
//
// It enforces and verifies journal_mode=DELETE, synchronous=FULL, foreign
// keys, a 5-second busy timeout and immediate transactions on one connection,
// and avoids SQLite's shared-memory WAL index, which is unsafe across hosts.
// Choose it when anything else, such as a backup job or the sqlite3 tool, must
// open the file while the application runs. The database must be file-backed.
// A database whose header declares WAL is converted to rollback journaling
// first, under an exclusive lock, and must then pass an integrity check that
// reads the whole file, so that open can be slow on a large database. The
// conversion fails and changes nothing when a non-empty -shm file exists or
// another process holds the database. The profile reduces concurrency to make
// one-process access predictable; it does not make the file safe for several
// application replicas. It fails with the same codes as Open.
func OpenNetworkFilesystem(ctx context.Context, config Config) (*provider.Database, error) {
	database, err := providerhandle.OpenSQLiteWithDurability(ctx, config.DataSourceName, internalsqlite.DurabilityNetworkFilesystem)
	if err != nil {
		return nil, err
	}
	return (*provider.Database)(database), nil
}

// OpenNetworkFilesystemWAL creates a verified SQLite handle for a database on
// a network filesystem that keeps write-ahead logging without the -shm file.
// Every connection sets locking_mode=EXCLUSIVE before it reads the database,
// so the WAL index lives in process memory, and the profile enforces and
// verifies journal_mode=WAL, exclusive locking, synchronous=FULL, foreign
// keys, a 5-second busy timeout and immediate transactions on one connection
// that never expires. A rollback-journal database is converted to WAL.
//
// The handle holds the database exclusively: while it is open no other
// process, replica, sqlite3 tool or backup job can read or write it; they fail
// with a busy error. Choose it over OpenNetworkFilesystem when one process
// owns the database and you want WAL's cheaper commits. Run migrations and
// golem doctor with the matching network-wal profile while the application is
// stopped. The database must be file-backed, and a non-empty -shm file next to
// it is refused because another process may be using it in ordinary WAL mode.
// It fails with the same codes as Open.
func OpenNetworkFilesystemWAL(ctx context.Context, config Config) (*provider.Database, error) {
	database, err := providerhandle.OpenSQLiteWithDurability(ctx, config.DataSourceName, internalsqlite.DurabilityNetworkFilesystemWAL)
	if err != nil {
		return nil, err
	}
	return (*provider.Database)(database), nil
}

// CheckpointForBackup prepares a verified SQLite database for an offline copy.
// It checkpoints WAL databases and verifies rollback-journal databases. The
// supplied handle must already be closed, and all other application readers
// and writers must have stopped. Busy ownership fails closed; this operation
// never deletes or truncates SQLite sidecar files directly.
func CheckpointForBackup(ctx context.Context, database *provider.Database) error {
	return providerhandle.CheckpointSQLiteForBackup(ctx, (*providerhandle.Database)(database))
}

// Snapshot copies a consistent database image to a new destination file in an
// existing, trusted local directory. The source must be an open verified local
// SQLite handle. It remains usable; the copy occupies one pooled connection.
// Network-filesystem profiles are not supported by this operation.
//
// Before publication, the private copy must pass integrity, foreign-key,
// physical-schema and exact reviewed-ledger verification against expected.
// SQLite normalizes only that private copy to DELETE journal mode. Verification
// uses a query-only connection; it requires filesystem write access for SQLite
// to validate CHECK constraints, but prohibits ordinary SQL writes.
// No existing destination, including an empty file or symlink, is overwritten.
// The destination and its -wal, -shm and -journal names must all be unused.
// Callers must exclude concurrent writers to that destination namespace;
// sidecar checks and publication are not one atomic filesystem operation.
// Cancellation before publication removes private staging. After publication,
// a finalization failure has provider.CodeSnapshotPublished and the destination
// remains present. Callers must distinguish that outcome before retrying.
//
// Snapshot does not restore a database, reconcile jobs or pending events, or
// change versions or client identity. It does not establish restore safety.
func Snapshot(ctx context.Context, database *provider.Database, expected golem.SchemaBundle, destination string) error {
	return providerhandle.SnapshotSQLite(ctx, (*providerhandle.Database)(database), expected, destination)
}
