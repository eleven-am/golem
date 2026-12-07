package handle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/jmoiron/sqlx"
)

func TestDatabaseCloseFailureIsStableClosedAndRedacted(t *testing.T) {
	const canary = "raw-driver-close-canary"
	raw := sql.OpenDB(closeFailureConnector{message: canary})
	if err := raw.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	database := newDatabase(sqlx.NewDb(raw, "close-failure"), golem.SQLite, Version{Major: 3, Minor: 38}, nil, PoolStatus{maximumOpen: 1, maximumIdle: 1})

	first := database.Close()
	second := database.Close()
	if first == nil || first != second {
		t.Fatalf("close errors are not stable: first=%v second=%v", first, second)
	}
	if strings.Contains(first.Error(), canary) || first.Error() != "provider close failed" {
		t.Fatalf("close failure was not redacted: %v", first)
	}
	if code, ok := CodeOf(first); !ok || code != CodeClose {
		t.Fatalf("close code=%q known=%t", code, ok)
	}
	if database.UnsafeSQLX() != nil {
		t.Fatal("failed close retained public raw-pool access")
	}
}

type closeFailureConnector struct{ message string }

func (connector closeFailureConnector) Connect(context.Context) (driver.Conn, error) {
	return &closeFailureConnection{message: connector.message}, nil
}

func (connector closeFailureConnector) Driver() driver.Driver {
	return closeFailureDriver{connector: connector}
}

type closeFailureDriver struct{ connector closeFailureConnector }

func (driver closeFailureDriver) Open(string) (driver.Conn, error) {
	return driver.connector.Connect(context.Background())
}

type closeFailureConnection struct{ message string }

func (*closeFailureConnection) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unsupported")
}
func (connection *closeFailureConnection) Close() error { return errors.New(connection.message) }
func (*closeFailureConnection) Begin() (driver.Tx, error) {
	return nil, errors.New("begin unsupported")
}
func (*closeFailureConnection) Ping(context.Context) error { return nil }

var _ driver.Connector = closeFailureConnector{}
var _ driver.Pinger = (*closeFailureConnection)(nil)
var _ io.Closer = (*closeFailureConnection)(nil)
