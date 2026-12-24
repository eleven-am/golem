package main

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	publicprovider "github.com/eleven-am/golem/go/provider"
	"github.com/jmoiron/sqlx"
)

func TestDoctorCloseFailureIsClosedAndRedacted(t *testing.T) {
	const canary = "P8_DOCTOR_RAW_DRIVER_CLOSE_CANARY"
	raw := sql.OpenDB(doctorCloseFailureConnector{message: canary})
	if err := raw.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	internal := providerhandle.AdoptUnverifiedForTest(sqlx.NewDb(raw, "p8-doctor-close"), providerhandle.Metadata{
		Provider: golem.SQLite, MaximumOpen: 1, MaximumIdle: 1,
	}, nil)
	database := (*publicprovider.Database)(internal)
	originalOpen := openDoctorDatabase
	openDoctorDatabase = func(context.Context, ir.Provider, string, sqliteProfile) (*publicprovider.Database, error) {
		return database, nil
	}
	t.Cleanup(func() { openDoctorDatabase = originalOpen })

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), writeSingleProviderModule(t), []string{"doctor", "--provider", "sqlite", "--dsn", "ignored", "--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor close failure code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String()+stderr.String(), canary) {
		t.Fatalf("doctor disclosed raw close failure: stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	var output doctorOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output.Capabilities != "fail" || !containsDoctorDiagnostic(output.Diagnostics, "GOLEM_DOCTOR_PROVIDER_CLOSE_FAILED", "error") {
		t.Fatalf("doctor did not classify close failure: %#v", output)
	}
	if database.UnsafeSQLX() != nil {
		t.Fatal("doctor close failure retained raw-pool access")
	}
}

type doctorCloseFailureConnector struct{ message string }

func (connector doctorCloseFailureConnector) Connect(context.Context) (driver.Conn, error) {
	return &doctorCloseFailureConnection{message: connector.message}, nil
}
func (connector doctorCloseFailureConnector) Driver() driver.Driver {
	return doctorCloseFailureDriver{connector: connector}
}

type doctorCloseFailureDriver struct{ connector doctorCloseFailureConnector }

func (value doctorCloseFailureDriver) Open(string) (driver.Conn, error) {
	return value.connector.Connect(context.Background())
}

type doctorCloseFailureConnection struct{ message string }

func (*doctorCloseFailureConnection) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("doctor query unavailable")
}
func (connection *doctorCloseFailureConnection) Close() error { return errors.New(connection.message) }
func (*doctorCloseFailureConnection) Begin() (driver.Tx, error) {
	return nil, errors.New("doctor transaction unavailable")
}
func (*doctorCloseFailureConnection) Ping(context.Context) error { return nil }

var _ driver.Connector = doctorCloseFailureConnector{}
var _ driver.Pinger = (*doctorCloseFailureConnection)(nil)
