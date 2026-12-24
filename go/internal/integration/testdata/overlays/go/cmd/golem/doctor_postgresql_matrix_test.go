package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

func exerciseP8DoctorPostgreSQLMatrix(t *testing.T, administrativeDSN string) {
	t.Helper()
	missingName := p8PostgreSQLDatabaseName()
	missingDSN, err := postgreSQLDSNForDatabase(administrativeDSN, missingName)
	if err != nil {
		t.Fatal(err)
	}
	module := writePostgreSQLProviderModule(t)
	assertDoctorState(t, module, "postgresql", missingDSN, doctorState{capabilities: "fail", history: "incomplete", schema: "unreachable", generation: "incompatible"})

	databaseDSN := testenv.DisposablePostgreSQLFrom(t, administrativeDSN)
	assertDoctorState(t, module, "postgresql", databaseDSN, doctorState{capabilities: "pass", history: "incomplete", schema: "drift", generation: "incompatible"})

	runP8Command(t, module, "migration", "new", "--name", "initial")
	assertDoctorState(t, module, "postgresql", databaseDSN, doctorState{capabilities: "pass", history: "pending", schema: "drift", generation: "incompatible"})
	runP8Command(t, module, "generate", "--app-out", "./app")
	assertDoctorState(t, module, "postgresql", databaseDSN, doctorState{capabilities: "pass", history: "pending", schema: "drift", generation: "current"})
	runP8Command(t, module, "migration", "apply", "--provider", "postgresql", "--dsn", databaseDSN)

	database, err := openDoctorDatabasePublic(context.Background(), ir.PostgreSQL, databaseDSN, sqliteProfileLocal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UnsafeSQLX().ExecContext(context.Background(), `INSERT INTO "public"."users" ("id") VALUES (8675309)`); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	moduleBefore := treeSnapshot(t, module)
	currentBefore := snapshotPostgreSQLDoctorState(t, databaseDSN)
	assertDoctorState(t, module, "postgresql", databaseDSN, doctorState{capabilities: "pass", history: "current", schema: "current", generation: "current"})
	if moduleAfter := treeSnapshot(t, module); !reflect.DeepEqual(moduleBefore, moduleAfter) {
		t.Fatal("current PostgreSQL doctor modified the application module")
	}
	if currentAfter := snapshotPostgreSQLDoctorState(t, databaseDSN); !reflect.DeepEqual(currentBefore, currentAfter) {
		t.Fatalf("current PostgreSQL doctor modified catalog, ledger, or user data:\nbefore=%#v\nafter=%#v", currentBefore, currentAfter)
	}

	database, err = openDoctorDatabasePublic(context.Background(), ir.PostgreSQL, databaseDSN, sqliteProfileLocal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UnsafeSQLX().ExecContext(context.Background(), `ALTER TABLE "public"."users" ADD COLUMN "p8_doctor_drift" text`); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	driftBefore := snapshotPostgreSQLDoctorState(t, databaseDSN)
	driftOutput := assertDoctorState(t, module, "postgresql", databaseDSN, doctorState{capabilities: "pass", history: "current", schema: "drift", generation: "current"})
	foundDrift := false
	for _, diagnostic := range driftOutput.Diagnostics {
		if diagnostic.Code != "GOLEM_DOCTOR_SCHEMA_DRIFT" {
			continue
		}
		foundDrift = true
		if diagnostic.ObjectType != "column" || diagnostic.ObjectName != "p8_doctor_drift" || diagnostic.Table != "users" {
			t.Fatalf("PostgreSQL drift diagnostic=%#v", diagnostic)
		}
	}
	if !foundDrift {
		t.Fatal("PostgreSQL drift diagnostic is absent")
	}
	if driftAfter := snapshotPostgreSQLDoctorState(t, databaseDSN); !reflect.DeepEqual(driftBefore, driftAfter) {
		t.Fatalf("drift PostgreSQL doctor modified catalog, ledger, or user data:\nbefore=%#v\nafter=%#v", driftBefore, driftAfter)
	}

	database, err = openDoctorDatabasePublic(context.Background(), ir.PostgreSQL, databaseDSN, sqliteProfileLocal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UnsafeSQLX().ExecContext(context.Background(), `UPDATE "_golem"."_golem_migrations" SET "chain_hash" = '0000000000000000000000000000000000000000000000000000000000000000'`); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	invalidBefore := snapshotPostgreSQLDoctorState(t, databaseDSN)
	assertDoctorState(t, module, "postgresql", databaseDSN, doctorState{capabilities: "pass", history: "invalid", schema: "drift", generation: "current"})
	if invalidAfter := snapshotPostgreSQLDoctorState(t, databaseDSN); !reflect.DeepEqual(invalidBefore, invalidAfter) {
		t.Fatalf("invalid-ledger PostgreSQL doctor modified catalog, ledger, or user data:\nbefore=%#v\nafter=%#v", invalidBefore, invalidAfter)
	}
}

func writePostgreSQLProviderModule(t *testing.T) string {
	t.Helper()
	module := writeSocialModule(t, false)
	filename := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte("golem.Providers(schema, golem.SQLite, golem.PostgreSQL)"), []byte("golem.Providers(schema, golem.PostgreSQL)"), 1)
	if err := os.WriteFile(filename, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return module
}

var p8PostgreSQLDatabaseNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
var p8PostgreSQLDBNameParameterPattern = regexp.MustCompile(`(?i)(^|[ \t\r\n])dbname[ \t\r\n]*=[ \t\r\n]*(?:'(?:\\.|[^'])*'|(?:\\.|[^ \t\r\n])*)`)

func p8PostgreSQLDatabaseName() string {
	return fmt.Sprintf("golem_p8_%d_%d", os.Getpid(), time.Now().UnixNano())
}

func postgreSQLDSNForDatabase(value, database string) (string, error) {
	if !p8PostgreSQLDatabaseNamePattern.MatchString(database) {
		return "", fmt.Errorf("invalid generated PostgreSQL database identifier")
	}
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return "", err
		}
		parsed.Path = "/" + database
		parsed.RawPath = ""
		return parsed.String(), nil
	}
	location := p8PostgreSQLDBNameParameterPattern.FindStringIndex(value)
	if location == nil {
		return "", fmt.Errorf("PostgreSQL keyword DSN has no explicit dbname")
	}
	prefix := value[location[0]:location[1]]
	leading := prefix[:len(prefix)-len(strings.TrimLeft(prefix, " \t\r\n"))]
	return value[:location[0]] + leading + "dbname=" + database + value[location[1]:], nil
}

func quoteP8PostgreSQLIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func quoteP8PostgreSQLLiteral(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}

type postgreSQLDoctorSnapshot struct {
	Catalog []string
	Ledger  []string
	UserIDs []int64
}

func snapshotPostgreSQLDoctorState(t *testing.T, dsn string) postgreSQLDoctorSnapshot {
	t.Helper()
	database, err := openDoctorDatabasePublic(context.Background(), ir.PostgreSQL, dsn, sqliteProfileLocal)
	if err != nil {
		t.Fatal(err)
	}
	pool := database.UnsafeSQLX()
	result := postgreSQLDoctorSnapshot{Catalog: []string{}, Ledger: []string{}, UserIDs: []int64{}}
	catalogSQL := `SELECT n.nspname || ':' || c.relkind::text || ':' || c.relname || ':' || COALESCE(a.attnum::text, '') || ':' || COALESCE(a.attname, '') || ':' || COALESCE(pg_catalog.format_type(a.atttypid, a.atttypmod), '') FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped WHERE n.nspname IN ('public', '_golem') ORDER BY n.nspname, c.relname, a.attnum`
	if err := pool.SelectContext(context.Background(), &result.Catalog, catalogSQL); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := pool.SelectContext(context.Background(), &result.Ledger, `SELECT migration_id || ':' || parent_chain_hash || ':' || chain_hash || ':' || file_checksums::text || ':' || before_physical_fingerprint || ':' || after_physical_fingerprint || ':' || phases::text || ':' || applied_at::text FROM "_golem"."_golem_migrations" ORDER BY migration_id`); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := pool.SelectContext(context.Background(), &result.UserIDs, `SELECT id FROM "public"."users" ORDER BY id`); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	return result
}
