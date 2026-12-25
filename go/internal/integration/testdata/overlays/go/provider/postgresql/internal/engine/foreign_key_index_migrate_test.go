package postgresql

import (
	"context"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

func foreignKeyIndexMigrationSchemas(t *testing.T, namespace physical.PhysicalName) (before, after physical.PhysicalSchema) {
	t.Helper()
	itemsID := ir.FieldID(id(951))
	childID, itemColumn := ir.FieldID(id(961)), ir.FieldID(id(962))
	bigint := physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}
	none := physical.PhysicalDefault{Kind: physical.DefaultNone}
	build := func(indexed bool) physical.PhysicalSchema {
		schema := livePostgreSQLMigrationSchema(t, namespace, false, false)
		children := physical.PhysicalTable{
			ID: ir.ModelID(id(960)), Name: "children",
			Columns: []physical.PhysicalColumn{
				{ID: childID, Name: "id", Ordinal: 0, Storage: bigint, Default: none},
				{ID: itemColumn, Name: "item_id", Ordinal: 1, Storage: bigint, Default: none},
			},
			PrimaryKey:  &physical.PhysicalKey{ID: ir.KeyID(id(963)), Name: "pk_children", Columns: []ir.FieldID{childID}},
			ForeignKeys: []physical.PhysicalForeignKey{{ID: ir.ForeignKeyID(id(964)), Name: "fk_children_item_id", Columns: []ir.FieldID{itemColumn}, ReferencedTable: ir.ModelID(id(950)), ReferencedColumns: []ir.FieldID{itemsID}, OnUpdate: ir.ActionNoAction, OnDelete: ir.ActionNoAction, Deferrable: ir.NotDeferrable}},
		}
		if indexed {
			children.Indexes = []physical.PhysicalIndex{{ID: ir.IndexID(id(965)), Name: "idx_children_item_id", Method: physical.IndexBTree, CreationMode: physical.IndexTransactional, Keys: []physical.IndexKey{{Column: &itemColumn, Direction: ir.SortAsc, Nulls: ir.NullsDefault}}}}
		}
		schema.Tables = append(schema.Tables, children)
		return normalizePostgreSQLMigrationSchema(t, schema)
	}
	return build(false), build(true)
}

func TestPlanIncrementalCreatesForeignKeyIndexInTransaction(t *testing.T) {
	before, after := foreignKeyIndexMigrationSchemas(t, "golem_fkidx_plan")
	entry := reviewedPostgreSQLEntry(t, "001_fk_index", before, after, nil)
	plan, err := New().PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	statement := `CREATE INDEX "idx_children_item_id" ON "golem_fkidx_plan"."children" USING BTREE ("item_id" ASC)`
	if sql := plan.SQL(); !strings.Contains(sql, statement) || strings.Contains(sql, "CONCURRENTLY") {
		t.Fatalf("plan SQL = %s", sql)
	}
}

func TestLivePostgreSQLMigrationCreatesForeignKeyIndex(t *testing.T) {
	dsn := testenv.DisposablePostgreSQL(t, testenv.PostgreSQLDSNVariable)
	provider := New()
	database, _, err := provider.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	const namespace = "golem_fkidx_live"
	cleanup := func() {
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "` + namespace + `" CASCADE`)
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "_golem" CASCADE`)
	}
	cleanup()
	defer cleanup()

	empty := canonicalEmptyPostgreSQLMigrationSchema(t, namespace)
	before, after := foreignKeyIndexMigrationSchemas(t, namespace)
	first, firstFiles := finalizePostgreSQLEntry(t, provider, reviewedPostgreSQLEntry(t, "001_initial", empty, before, nil))
	second, secondFiles := finalizePostgreSQLEntry(t, provider, reviewedPostgreSQLEntry(t, "002_fk_index", before, after, &first))
	manifest := reviewedPostgreSQLManifest(provider, first, second)
	files := mergePostgreSQLMigrationFiles(firstFiles, secondFiles)
	for _, stage := range []string{"bootstrap", "incremental"} {
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
	}
	var definition string
	if err := database.Get(&definition, `SELECT indexdef FROM pg_catalog.pg_indexes WHERE schemaname=$1 AND tablename='children' AND indexname='idx_children_item_id'`, namespace); err != nil {
		t.Fatalf("foreign-key index missing after migration: %v", err)
	}
	if !strings.HasSuffix(definition, `USING btree (item_id)`) {
		t.Fatalf("index definition = %q", definition)
	}
}
