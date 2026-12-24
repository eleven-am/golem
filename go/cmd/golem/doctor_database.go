package main

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	providerdrift "github.com/eleven-am/golem/go/internal/provider/drift"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
	"github.com/eleven-am/golem/go/internal/tooling/migration/workflow"

	publicprovider "github.com/eleven-am/golem/go/provider"
	providerpostgresql "github.com/eleven-am/golem/go/provider/postgresql"
)

// diagnoseDatabase opens the provider database through the public provider
// packages and reports whether it is reachable, whether its migration ledger
// matches the reviewed history, and whether its schema matches the expected
// provider schema. It closes the database and reports a close failure.
func diagnoseDatabase(ctx context.Context, output *doctorOutput, options doctorOptions, expected pipeline.ProviderResult, history workflow.History) {
	database, err := openDoctorDatabase(ctx, options.provider, options.dsn, options.profile)
	if err != nil {
		output.add("GOLEM_DOCTOR_PROVIDER_UNREACHABLE", "error")
		return
	}
	output.Capabilities = "pass"
	output.add("GOLEM_DOCTOR_CAPABILITIES_PASS", "info")
	if len(history.Manifest.Entries) != 0 {
		diagnoseLedger(ctx, output, options.provider, database, expected, history)
	}
	diagnoseSchema(ctx, output, options.provider, database, expected)
	if err := database.Close(); err != nil {
		output.Capabilities = "fail"
		output.add("GOLEM_DOCTOR_PROVIDER_CLOSE_FAILED", "error")
	}
}

func diagnoseLedger(ctx context.Context, output *doctorOutput, provider ir.Provider, database *publicprovider.Database, expected pipeline.ProviderResult, history workflow.History) {
	ledger, err := readDoctorLedger(ctx, provider, database, expected.Schema.System)
	switch {
	case err != nil:
		output.History = "incomplete"
		output.add("GOLEM_DOCTOR_LEDGER_UNREADABLE", "error")
	case verifyLedgerPrefix(history.Manifest, ledger) != nil:
		output.History = "invalid"
		output.add("GOLEM_DOCTOR_LEDGER_INVALID", "error")
	case len(ledger) < len(history.Manifest.Entries):
		output.History = "pending"
		output.add("GOLEM_DOCTOR_HISTORY_PENDING", "warning")
	default:
		output.History = "current"
		output.add("GOLEM_DOCTOR_HISTORY_CURRENT", "info")
	}
}

func diagnoseSchema(ctx context.Context, output *doctorOutput, provider ir.Provider, database *publicprovider.Database, expected pipeline.ProviderResult) {
	inspection := inspectDoctorSchema(ctx, provider, database, expected)
	switch inspection.status {
	case "unreachable":
		output.Schema = "unreachable"
		output.add("GOLEM_DOCTOR_SCHEMA_UNREACHABLE", "error")
	case "drift":
		output.Schema = "drift"
		if inspection.object.Name == "" {
			output.add("GOLEM_DOCTOR_SCHEMA_DRIFT", "error")
		} else {
			output.addObject("GOLEM_DOCTOR_SCHEMA_DRIFT", "error", inspection.object)
		}
	default:
		output.Schema = "current"
		output.add("GOLEM_DOCTOR_SCHEMA_CURRENT", "info")
	}
}

// openDoctorDatabase is a variable so the command's lifecycle can be observed
// by black-box package tests without adding a production provider seam. The
// default always opens through the public provider packages.
var openDoctorDatabase = openDoctorDatabasePublic

func openDoctorDatabasePublic(ctx context.Context, provider ir.Provider, dsn string, profile sqliteProfile) (*publicprovider.Database, error) {
	switch provider {
	case ir.SQLite:
		existing, err := sqliteExistingDataSourceName(dsn)
		if err != nil {
			return nil, err
		}
		return profile.open(ctx, existing)
	case ir.PostgreSQL:
		return providerpostgresql.Open(ctx, providerpostgresql.Config{DataSourceName: dsn})
	default:
		return nil, errors.New("unsupported provider")
	}
}

func sqliteExistingDataSourceName(value string) (string, error) {
	if strings.TrimSpace(value) == "" || strings.Contains(value, "#") {
		return "", errors.New("sqlite doctor data source is invalid")
	}
	base, rawQuery, _ := strings.Cut(value, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", errors.New("sqlite doctor data source is invalid")
	}
	var modes []string
	for key, values := range query {
		if strings.EqualFold(strings.TrimSpace(key), "mode") {
			modes = append(modes, values...)
			if key != "mode" {
				query.Del(key)
			}
		}
	}
	if len(modes) > 1 {
		return "", errors.New("sqlite doctor data source is invalid")
	}
	mode := "rw"
	if len(modes) == 1 {
		mode = strings.ToLower(strings.TrimSpace(modes[0]))
		if mode != "ro" && mode != "rw" {
			return "", errors.New("sqlite doctor requires an existing database")
		}
	}
	query.Set("mode", mode)
	if !strings.HasPrefix(strings.ToLower(base), "file:") {
		base = "file:" + base
	}
	return base + "?" + query.Encode(), nil
}

func readDoctorLedger(ctx context.Context, provider ir.Provider, database *publicprovider.Database, system physical.SystemSchema) ([]migration.LedgerEntry, error) {
	pool := database.UnsafeSQLX()
	if pool == nil {
		return nil, errors.New("provider pool unavailable")
	}
	switch provider {
	case ir.SQLite:
		return sqliteTooling().ReadLedgerForSchema(ctx, pool, system)
	case ir.PostgreSQL:
		return postgresqlTooling().ReadLedgerForSchema(ctx, pool, system)
	default:
		return nil, errors.New("unsupported provider")
	}
}

type doctorSchemaInspection struct {
	status string
	object providerdrift.Object
}

func inspectDoctorSchema(ctx context.Context, provider ir.Provider, database *publicprovider.Database, expected pipeline.ProviderResult) doctorSchemaInspection {
	pool := database.UnsafeSQLX()
	if pool == nil {
		return doctorSchemaInspection{status: "unreachable"}
	}
	var actual physical.PhysicalSchema
	var err error
	switch provider {
	case ir.SQLite:
		actual, err = sqliteTooling().Introspect(ctx, pool, expected.Schema)
	case ir.PostgreSQL:
		actual, err = postgresqlTooling().Introspect(ctx, pool, expected.Schema)
	default:
		return doctorSchemaInspection{status: "unreachable"}
	}
	if err != nil {
		if !doctorCatalogReadable(ctx, provider, pool) {
			return doctorSchemaInspection{status: "unreachable"}
		}
		object, ok := providerdrift.Inspect(err)
		if !ok {
			object = providerdrift.Object{Type: "schema", Name: string(expected.Schema.Namespace.Name)}
		}
		return doctorSchemaInspection{status: "drift", object: object}
	}
	wantPhysical, wantErr := physical.PhysicalFingerprint(expected.Schema)
	gotPhysical, gotErr := physical.PhysicalFingerprint(actual)
	wantSystem, wantSystemErr := physical.SystemFingerprint(expected.Schema.Provider, expected.Schema.System)
	gotSystem, gotSystemErr := physical.SystemFingerprint(actual.Provider, actual.System)
	if wantErr != nil || gotErr != nil || wantSystemErr != nil || gotSystemErr != nil {
		return doctorSchemaInspection{status: "unreachable"}
	}
	if wantPhysical != gotPhysical || wantSystem != gotSystem {
		object, ok := providerdrift.Between(expected.Schema, actual)
		if !ok {
			object = providerdrift.Object{Type: "schema", Name: string(expected.Schema.Namespace.Name)}
		}
		return doctorSchemaInspection{status: "drift", object: object}
	}
	return doctorSchemaInspection{status: "current"}
}

func doctorCatalogReadable(ctx context.Context, provider ir.Provider, pool interface {
	GetContext(context.Context, any, string, ...any) error
}) bool {
	if ctx.Err() != nil {
		return false
	}
	var marker int
	var err error
	switch provider {
	case ir.SQLite:
		err = pool.GetContext(ctx, &marker, "SELECT count(*) FROM sqlite_schema")
	case ir.PostgreSQL:
		err = pool.GetContext(ctx, &marker, "SELECT count(*) FROM pg_catalog.pg_class")
	default:
		return false
	}
	return err == nil
}
