package sqlite

import (
	"context"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
)

func foreignKeyIndexMigrationSchemas(t *testing.T) (before, after physical.PhysicalSchema) {
	t.Helper()
	before = foreignKeyMigrationFixtureSchema(t, false)
	after = foreignKeyMigrationFixtureSchema(t, false)
	itemColumn := ir.FieldID("20000000000000000000000000000012")
	for position := range after.Tables {
		if after.Tables[position].Name == "children" {
			after.Tables[position].Indexes = []physical.PhysicalIndex{{
				ID: "50000000000000000000000000000011", Name: "idx_children_item_id", Method: physical.IndexBTree, CreationMode: physical.IndexTransactional,
				Keys: []physical.IndexKey{{Column: &itemColumn, Direction: ir.SortAsc, Nulls: ir.NullsDefault}},
			}}
		}
	}
	return before, normalizeMigrationFixture(t, after)
}

func TestSQLiteIncrementalMigrationCreatesForeignKeyIndex(t *testing.T) {
	ctx := context.Background()
	provider := New()
	before, after := foreignKeyIndexMigrationSchemas(t)
	database := openMigrationFixture(t, provider, before, "fk_index.db")
	manifest, files := migrationFixtureManifest(t, before, after, "001_fk_index.sql", nil)
	if err := provider.ApplyMigration(ctx, database, manifest, files); err != nil {
		t.Fatal(err)
	}
	var definition string
	if err := database.GetContext(ctx, &definition, `SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_children_item_id' AND tbl_name='children'`); err != nil {
		t.Fatalf("foreign-key index missing after migration: %v", err)
	}
	if definition != `CREATE INDEX "idx_children_item_id" ON "children" ("item_id" ASC)` {
		t.Fatalf("index definition = %q", definition)
	}
}
