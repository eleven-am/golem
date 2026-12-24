package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	providerdrift "github.com/eleven-am/golem/go/internal/provider/drift"
	publicprovider "github.com/eleven-am/golem/go/provider"
	providersqlite "github.com/eleven-am/golem/go/provider/sqlite"
)

func TestDoctorSchemaDriftNamesCatalogObject(t *testing.T) {
	output := newDoctorOutput("sqlite")
	output.Schema = "drift"
	output.addObject("GOLEM_DOCTOR_SCHEMA_DRIFT", "error", providerdrift.Object{Type: "trigger", Name: "messages_fts_ad", Table: "messages"})
	var human bytes.Buffer
	if err := writeDoctorOutput(&human, output, false); err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`GOLEM_DOCTOR_SCHEMA_DRIFT error`, `object=trigger`, `name="messages_fts_ad"`, `table="messages"`} {
		if !strings.Contains(human.String(), fragment) {
			t.Fatalf("doctor output missing %q:\n%s", fragment, human.String())
		}
	}
	var encoded bytes.Buffer
	if err := writeDoctorOutput(&encoded, output, true); err != nil {
		t.Fatal(err)
	}
	var decoded doctorOutput
	if err := json.Unmarshal(encoded.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Diagnostics) != 1 || decoded.Diagnostics[0] != output.Diagnostics[0] {
		t.Fatalf("doctor JSON diagnostics=%#v want=%#v", decoded.Diagnostics, output.Diagnostics)
	}
}

func TestDoctorIsReadOnlyAndUsesPublicProviderLifecycle(t *testing.T) {
	module := writeSingleProviderModule(t)
	databasePath := filepath.Join(t.TempDir(), "read-only.db")
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), module, []string{"migration", "new", "--name", "initial"}, &stdout, &stderr); code != 0 {
		t.Fatalf("migration new code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), module, []string{"migration", "apply", "--provider", "sqlite", "--dsn", databasePath}, &stdout, &stderr); code != 0 {
		t.Fatalf("migration apply code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	database, err := providersqlite.Open(context.Background(), providersqlite.Config{DataSourceName: "file:" + databasePath})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UnsafeSQLX().Exec(`INSERT INTO "users" ("id") VALUES (8675309)`); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	before := treeSnapshot(t, module)
	databaseBefore := snapshotSQLiteDoctorState(t, databasePath)
	fileBefore, err := os.ReadFile(databasePath)
	if err != nil {
		t.Fatal(err)
	}

	originalOpen := openDoctorDatabase
	var observed []*publicprovider.Database
	openDoctorDatabase = func(ctx context.Context, provider ir.Provider, dsn string, profile sqliteProfile) (*publicprovider.Database, error) {
		opened, openErr := originalOpen(ctx, provider, dsn, profile)
		if opened != nil {
			observed = append(observed, opened)
		}
		return opened, openErr
	}
	t.Cleanup(func() { openDoctorDatabase = originalOpen })

	done := make(chan struct{})
	found := make(chan string, 1)
	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				matches, _ := filepath.Glob(filepath.Join(module, ".golem-prospective-*.mod"))
				if len(matches) != 0 {
					select {
					case found <- matches[0]:
					default:
					}
					return
				}
			}
		}
	}()
	stdout.Reset()
	stderr.Reset()
	code := run(context.Background(), module, []string{"doctor", "--provider", "sqlite", "--dsn", databasePath, "--json"}, &stdout, &stderr)
	close(done)
	wait.Wait()
	if code != 0 {
		t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	select {
	case name := <-found:
		t.Fatalf("doctor created prospective module file %s", name)
	default:
	}
	if after := treeSnapshot(t, module); !reflect.DeepEqual(before, after) {
		t.Fatal("doctor modified the application module")
	}
	if after := snapshotSQLiteDoctorState(t, databasePath); !reflect.DeepEqual(databaseBefore, after) {
		t.Fatalf("doctor modified catalog, ledger, or user data:\nbefore=%#v\nafter=%#v", databaseBefore, after)
	}
	fileAfter, err := os.ReadFile(databasePath)
	if err != nil || !bytes.Equal(fileBefore, fileAfter) {
		t.Fatalf("doctor changed SQLite bytes: err=%v", err)
	}
	if len(observed) != 1 {
		t.Fatalf("doctor public provider opens=%d want 1", len(observed))
	}
	if observed[0].Provider() != "sqlite" || observed[0].UnsafeSQLX() != nil {
		t.Fatalf("doctor did not close its public provider handle: provider=%q pool=%p", observed[0].Provider(), observed[0].UnsafeSQLX())
	}
}

type sqliteDoctorSnapshot struct {
	Catalog []string
	Ledger  []string
	UserIDs []int64
}

func snapshotSQLiteDoctorState(t *testing.T, databasePath string) sqliteDoctorSnapshot {
	t.Helper()
	database, err := providersqlite.Open(context.Background(), providersqlite.Config{DataSourceName: "file:" + databasePath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	pool := database.UnsafeSQLX()
	if pool == nil {
		t.Fatal("SQLite snapshot provider returned no pool")
	}
	result := sqliteDoctorSnapshot{Catalog: []string{}, Ledger: []string{}, UserIDs: []int64{}}
	if err := pool.SelectContext(context.Background(), &result.Catalog, `SELECT type || ':' || name || ':' || COALESCE(sql, '') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`); err != nil {
		t.Fatal(err)
	}
	if err := pool.SelectContext(context.Background(), &result.Ledger, `SELECT migration_id || ':' || parent_chain_hash || ':' || chain_hash || ':' || file_checksums || ':' || before_physical_fingerprint || ':' || after_physical_fingerprint || ':' || phases || ':' || applied_at FROM _golem_migrations ORDER BY migration_id`); err != nil {
		t.Fatal(err)
	}
	if err := pool.SelectContext(context.Background(), &result.UserIDs, `SELECT id FROM users ORDER BY id`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	return result
}
