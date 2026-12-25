package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/eleven-am/golem/go/queue"
	"github.com/jmoiron/sqlx"
)

const (
	incompatibleMessage = "P8_RUNTIME_MIGRATION: live migration state is incompatible"
	invalidMessage      = "P8_RUNTIME_MIGRATION: reviewed migration state is invalid"
)

type busyLedgerBackend struct {
	providerhandle.Operations
	failure error
}

func (backend busyLedgerBackend) ReadLedgerForSchema(context.Context, *sqlx.DB, physical.SystemSchema) ([]migration.LedgerEntry, error) {
	return nil, backend.failure
}

func ledgerCheckSystem() physical.SystemSchema {
	return physical.SystemSchema{Namespace: physical.Namespace{Name: "main"}, Objects: []physical.SystemObject{{Kind: physical.SystemMigrationLedger, Version: 1, Name: "_golem_migrations"}}}
}

func ledgerCheck(ctx context.Context, t *testing.T, backend providerhandle.Operations) error {
	t.Helper()
	database := sqlx.MustOpen("sqlite", "file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared")
	t.Cleanup(func() { _ = database.Close() })
	err := verifyReviewedMigrationLedger(ctx, database, backend, ledgerCheckSystem(), &reviewedMigrationStartup{manifest: migration.Manifest{Entries: []migration.ManifestEntry{{ID: "0001_initial"}}}})
	if err == nil {
		t.Fatal("ledger check unexpectedly passed")
	}
	return migrationCheckFailure(ctx, backend, "verify live migration state", incompatibleMessage, err)
}

func realBusyFailure(t *testing.T) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "busy.db")
	holder, err := testproviders.SQLite().Open(context.Background(), "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	locker, err := holder.Connx(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = locker.Close() })
	if _, err := locker.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	contender, err := testproviders.SQLite().Open(context.Background(), "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = contender.Close() })
	connection, err := contender.Connx(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	if _, err := connection.ExecContext(context.Background(), "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	_, busy := connection.ExecContext(context.Background(), "BEGIN IMMEDIATE")
	if busy == nil {
		t.Fatal("contending write transaction was not refused")
	}
	return busy
}

func TestMigrationCheckReportsACancelledContextAsItself(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ledgerCheck(ctx, t, testproviders.SQLite())
	if strings.HasPrefix(err.Error(), "P8_RUNTIME_MIGRATION") || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ledger check reported %v", err)
	}
}

func TestMigrationCheckReportsAnExpiredDeadlineAsItself(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	err := ledgerCheck(ctx, t, testproviders.SQLite())
	if strings.HasPrefix(err.Error(), "P8_RUNTIME_MIGRATION") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired ledger check reported %v", err)
	}
}

func TestMigrationCheckReportsTransientDatabaseFailureAsAStoreFailure(t *testing.T) {
	busy := realBusyFailure(t)
	err := ledgerCheck(context.Background(), t, busyLedgerBackend{Operations: testproviders.SQLite(), failure: busy})
	if strings.HasPrefix(err.Error(), "P8_RUNTIME_MIGRATION") || !errors.Is(err, busy) {
		t.Fatalf("busy ledger check reported %v", err)
	}
	if code, ok := queue.CodeOf(err); !ok || code != queue.CodeStoreFailure {
		t.Fatalf("busy ledger check code = %q, %v", code, ok)
	}
}

func TestMigrationCheckKeepsTheExactP8TextAndWrapsTheCause(t *testing.T) {
	err := ledgerCheck(context.Background(), t, testproviders.SQLite())
	if err.Error() != incompatibleMessage {
		t.Fatalf("ledger mismatch reported %q", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatal("ledger mismatch dropped its cause")
	}
	cause := errors.New("manifest rejected")
	invalid := migrationCheckFailure(context.Background(), testproviders.SQLite(), "prepare reviewed migration state", invalidMessage, cause)
	if invalid.Error() != invalidMessage || !errors.Is(invalid, cause) {
		t.Fatalf("invalid reviewed state reported %q", invalid)
	}
}
