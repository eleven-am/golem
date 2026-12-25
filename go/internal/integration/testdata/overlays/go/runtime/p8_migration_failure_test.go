package runtime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/eleven-am/golem/go/observe"
	publicsqlite "github.com/eleven-am/golem/go/provider/sqlite"
	"github.com/jmoiron/sqlx"
)

const (
	incompatibleMessage = "P8_RUNTIME_MIGRATION: live migration state is incompatible"
	invalidMessage      = "P8_RUNTIME_MIGRATION: reviewed migration state is invalid"
)

func isInvalidReviewedState(err error, detail string) bool {
	return err != nil && err.Error() == invalidMessage && errors.Unwrap(err) != nil && strings.Contains(errors.Unwrap(err).Error(), detail)
}

type scriptedLedgerBackend struct {
	providerhandle.Operations
	ledger  []migration.LedgerEntry
	failure error
	after   func()
}

func (backend scriptedLedgerBackend) ReadLedgerForSchema(context.Context, *sqlx.DB, physical.SystemSchema) ([]migration.LedgerEntry, error) {
	if backend.after != nil {
		backend.after()
	}
	return backend.ledger, backend.failure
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
	return err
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

func TestLedgerReadOnAnEndedContextReportsTheContextError(t *testing.T) {
	read := errors.New("driver read failure")
	for name, ended := range map[string]func() (context.Context, error){
		"cancelled": func() (context.Context, error) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, context.Canceled
		},
		"expired": func() (context.Context, error) {
			ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			t.Cleanup(cancel)
			return ctx, context.DeadlineExceeded
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, want := ended()
			err := ledgerCheck(ctx, t, scriptedLedgerBackend{Operations: testproviders.SQLite(), failure: read})
			if strings.Contains(err.Error(), "P8_RUNTIME_MIGRATION") || !errors.Is(err, want) || !errors.Is(err, read) {
				t.Fatalf("ended ledger read reported %v", err)
			}
		})
	}
}

func TestLedgerReadFailureThatIsNotTransientReportsP8WithItsCause(t *testing.T) {
	read := errors.New("ledger table is unreadable")
	err := ledgerCheck(context.Background(), t, scriptedLedgerBackend{Operations: testproviders.SQLite(), failure: read})
	if err.Error() != incompatibleMessage || !errors.Is(err, read) {
		t.Fatalf("unclassified ledger read reported %v", err)
	}
}

func TestEndedLedgerReadErrorIsOneLine(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ledgerCheck(ctx, t, scriptedLedgerBackend{Operations: testproviders.SQLite(), failure: errors.New("driver read failure")})
	if want := "read live migration ledger: driver read failure: context canceled"; err.Error() != want {
		t.Fatalf("ended ledger read text = %q, want %q", err.Error(), want)
	}
}

func TestMigrationCheckObservationMatchesTheReportedFailure(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		outcome observe.Outcome
		reason  observe.Reason
	}{
		{"migration problem", migrationStateError{message: incompatibleMessage, cause: errors.New("mismatch")}, observe.OutcomeRefused, observe.ReasonMigrationHistory},
		{"deadline", fmt.Errorf("read: %w", context.DeadlineExceeded), observe.OutcomeCancelled, observe.ReasonTimeout},
		{"cancelled", fmt.Errorf("read: %w", context.Canceled), observe.OutcomeCancelled, observe.ReasonNone},
		{"transient", errors.New("database is locked"), observe.OutcomeFailure, observe.ReasonProvider},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			outcome, reason := migrationCheckObservation(test.err)
			if outcome != test.outcome || reason != test.reason {
				t.Fatalf("observed %v/%v, want %v/%v", outcome, reason, test.outcome, test.reason)
			}
		})
	}
}

func TestLedgerReadBusyIsReturnedAsTheDatabaseError(t *testing.T) {
	busy := realBusyFailure(t)
	err := ledgerCheck(context.Background(), t, scriptedLedgerBackend{Operations: testproviders.SQLite(), failure: busy})
	if strings.Contains(err.Error(), "P8_RUNTIME_MIGRATION") || !errors.Is(err, busy) {
		t.Fatalf("busy ledger read reported %v", err)
	}
}

func TestLedgerMismatchAfterTheContextEndsStillReportsP8(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := ledgerCheck(ctx, t, scriptedLedgerBackend{Operations: testproviders.SQLite(), after: cancel})
	if err.Error() != incompatibleMessage || errors.Unwrap(err) == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("mismatch after cancellation reported %v", err)
	}
}

type verifiedLedgerFixture struct {
	config   Config[policyFactRuntimePrincipal, policyFactRuntimeActor]
	database *sqlx.DB
}

func newVerifiedLedgerFixture(t *testing.T) verifiedLedgerFixture {
	t.Helper()
	source := sqliteRestoreFixture(t)
	source.stop()
	if err := source.applicationConfig.Database.Close(); err != nil {
		t.Fatal(err)
	}
	database, err := publicsqlite.Open(context.Background(), source.databaseConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	config := source.applicationConfig
	config.Database = database
	return verifiedLedgerFixture{config: config, database: database.UnsafeSQLX()}
}

func TestOpenReportsAMismatchedLedgerAsP8(t *testing.T) {
	fixture := newVerifiedLedgerFixture(t)
	fixture.database.MustExec(`DELETE FROM _golem_migrations`)
	_, err := Open(context.Background(), fixture.config)
	if err == nil || err.Error() != incompatibleMessage || errors.Unwrap(err) == nil {
		t.Fatalf("mismatched ledger reported %v", err)
	}
}

func TestOpenReportsAnUnmigratedDatabaseAsP8(t *testing.T) {
	fixture := newVerifiedLedgerFixture(t)
	fixture.database.MustExec(`DROP TABLE _golem_migrations`)
	_, err := Open(context.Background(), fixture.config)
	if err == nil || err.Error() != incompatibleMessage || errors.Unwrap(err) == nil {
		t.Fatalf("unmigrated database reported %v", err)
	}
}

func TestOpenReportsInvalidReviewedStateAsP8WhateverTheContext(t *testing.T) {
	fixture := newVerifiedLedgerFixture(t)
	original := fixture.config.Bundle
	var providers []golem.ProviderSchemaDocument
	for _, provider := range original.Providers() {
		providers = append(providers, golem.GeneratedProviderSchemaDocument(provider.Provider(), provider.SystemFingerprint(), provider.Schema()))
	}
	fixture.config.Bundle = golem.GeneratedSchemaBundle(original.GenerationDigest(), original.GeneratorVersion(), original.TemplateABIVersion(), original.Model(), original.Contract(), providers...)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Open(ctx, fixture.config)
	if err == nil || err.Error() != invalidMessage || errors.Unwrap(err) == nil {
		t.Fatalf("invalid reviewed state under a cancelled context reported %v", err)
	}
}
