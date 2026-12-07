package sqlite

import (
	"database/sql"

	"github.com/ncruces/go-sqlite3/driver"
)

func openVectorTest(dsn string) (*sql.DB, error) { return driver.Open(dsn, nil) }
