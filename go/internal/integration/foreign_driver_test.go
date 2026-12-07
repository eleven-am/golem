package integration

import (
	"database/sql"
	"testing"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"

	_ "modernc.org/sqlite"
)

func TestSelectedProvidersRejectUnrelatedSQLiteDriverFaults(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.Exec("CREATE TABLE fixture (id INTEGER PRIMARY KEY); INSERT INTO fixture VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	_, collision := database.Exec("INSERT INTO fixture VALUES (1)")
	if collision == nil {
		t.Fatal("fixture did not produce a real unique collision")
	}
	for _, provider := range []providerfault.Classifier{testproviders.SQLite(), testproviders.PostgreSQL()} {
		if fault := provider.ClassifyProviderFault(collision); fault != providerfault.None {
			t.Fatalf("unrelated driver fault classified as %v", fault)
		}
	}
}
