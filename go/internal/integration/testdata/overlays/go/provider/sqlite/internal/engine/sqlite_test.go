package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	"github.com/eleven-am/golem/go/internal/physical"
	providerdrift "github.com/eleven-am/golem/go/internal/provider/drift"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	sqlitevec "github.com/eleven-am/golem/go/internal/semantic/vector"
	"github.com/jmoiron/sqlx"
)

func TestSemanticIndexUsesManagedExactVectorStorage(t *testing.T) {
	provider := New()
	model := socialModelIR()
	payload, err := semanticcontract.Encode(semanticcontract.Index{
		Name: "related", Space: "content", Dimensions: 3,
		Fields: []string{id(21), id(22)}, Metric: "cosine",
	})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{
		ID: ir.ExtensionID(id(70)), Provider: ir.SQLite, Version: semanticcontract.Version,
		Owner: ir.ObjectID(id(2)), Kind: semanticcontract.IndexKind, Payload: payload,
	})
	schema, err := provider.Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(schema.Extensions) != 1 {
		t.Fatalf("extensions = %#v", schema.Extensions)
	}
	database, _, err := provider.Open(context.Background(), filepath.Join(t.TempDir(), "semantic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := provider.ApplyInitial(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
	base := "_golem_semantic_" + id(70)
	for key, values := range map[string][]float32{"a": {1, 0, 0}, "b": {0.8, 0.2, 0}, "c": {0, 1, 0}} {
		encoded, encodeErr := sqlitevec.Serialize(values, 3)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		if _, err := database.Exec(`INSERT INTO "`+base+`_state" (record_key,source_hash,space_fingerprint,status,updated_at,"tenant_id","id") VALUES (?,x'01','space-v1','ready',1,?,?)`, key, "tenant-"+key, key); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`INSERT INTO "`+base+`_vec" (record_key,embedding) VALUES (?,?)`, key, encoded); err != nil {
			t.Fatal(err)
		}
	}
	query, _ := sqlitevec.Serialize([]float32{1, 0, 0}, 3)
	var keys []string
	rows, err := database.Queryx(`SELECT record_key FROM "`+base+`_vec" ORDER BY vec1_cos_distance(embedding,?),record_key`, query)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keys, []string{"a", "b", "c"}) {
		t.Fatalf("nearest keys = %v", keys)
	}
	if err := provider.Verify(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
	script, err := provider.RenderInitial(schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		`"updated_at" INTEGER NOT NULL, "tenant_id" TEXT NOT NULL, "id" TEXT NOT NULL, "ambiguous_strikes" INTEGER NOT NULL DEFAULT 0 CHECK ("ambiguous_strikes" >= 0), PRIMARY KEY ("record_key")`,
		`CREATE INDEX "` + base + `_state_identity" ON "` + base + `_state" ("tenant_id" ASC, "id" ASC)`,
		`CREATE INDEX "` + base + `_state_stale" ON "` + base + `_state" ("record_key" ASC) WHERE "status" <> 'ready'`,
		`CREATE TABLE "` + base + `_vec" ("record_key" TEXT NOT NULL PRIMARY KEY, "embedding" BLOB NOT NULL, CHECK (length("embedding") = 12)) STRICT`,
	} {
		if !strings.Contains(script.SQL(), fragment) {
			t.Fatalf("semantic shadow DDL missing %q:\n%s", fragment, script.SQL())
		}
	}
}

func TestFullTextIndexIsTransactionalManagedStorage(t *testing.T) {
	provider := New()
	model := socialModelIR()
	email := model.Models[0].Fields[1]
	generatedID := ir.FieldID(id(19))
	emailExpr := schemaField(email.ID, email.Scalar.Type, email.Scalar.Nullable)
	lowerExpr := ir.SchemaExprIR{Kind: ir.SchemaExprFunction, ResultType: email.Scalar.Type, Symbol: &ir.SchemaSymbolRef{Identity: "golem.schema.function.lower.v1", Kind: ir.SchemaSymbolFunction, Name: "lower", Version: 1, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true}, Operands: []ir.SchemaExprIR{emailExpr}, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true, ReferencedFields: []ir.FieldID{email.ID}}
	model.Models[0].Fields = append(model.Models[0].Fields, ir.FieldIR{ID: generatedID, GoName: "SearchEmail", DeclarationOrder: uint32(len(model.Models[0].Fields)), Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Column: "rank", Type: email.Scalar.Type, DatabaseReadOnly: true, Generation: &ir.GeneratedColumnIR{Expr: lowerExpr, Storage: ir.GeneratedStored, Provider: ir.ProviderScopePortable}}})
	payload, err := fulltextcontract.Encode(fulltextcontract.Index{
		Name: "content", Folding: fulltextcontract.FoldingDiacritics, Prefix: []uint8{2, 3},
		Fields: []fulltextcontract.Field{{ID: string(generatedID), Weight: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: ir.ExtensionID(id(70)), Provider: ir.SQLite, Version: fulltextcontract.Version, Owner: ir.ObjectID(id(1)), Kind: fulltextcontract.IndexKind, Payload: payload})
	schema, err := provider.Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	databasePath := filepath.Join(t.TempDir(), "fulltext.db")
	database, _, err := provider.Open(context.Background(), databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := provider.ApplyInitial(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
	base := "_golem_fulltext_" + id(70)
	if _, err := database.Exec(`INSERT INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000001','Renée@example.test',1)`); err != nil {
		t.Fatal(err)
	}
	assertMatches := func(query string, want int) {
		t.Helper()
		var got int
		if err := database.Get(&got, `SELECT count(*) FROM "`+base+`_fts" WHERE "`+base+`_fts" MATCH ?`, query); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("query %q matched %d rows, want %d", query, got, want)
		}
	}
	assertMatches("renee", 1)
	if _, err := database.Exec(`INSERT OR REPLACE INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000001','Καφές@example.test',2)`); err != nil {
		t.Fatal(err)
	}
	assertMatches("renee", 0)
	assertMatches("Καφες", 1)
	var indexedRows int
	if err := database.Get(&indexedRows, `SELECT count(*) FROM "`+base+`_fts"`); err != nil {
		t.Fatal(err)
	}
	if indexedRows != 1 {
		t.Fatalf("replacement left %d indexed rows, want 1", indexedRows)
	}
	if _, err := database.Exec(`INSERT OR REPLACE INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000001','Renée@example.test',3)`); err != nil {
		t.Fatal(err)
	}
	assertMatches("Καφες", 0)
	assertMatches("renee", 1)
	transaction, err := database.Beginx()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transaction.Exec(`UPDATE users SET email='other@example.test' WHERE id='00000000-0000-4000-8000-000000000001'`); err != nil {
		t.Fatal(err)
	}
	if err := transaction.Rollback(); err != nil {
		t.Fatal(err)
	}
	assertMatches("renee", 1)
	if _, err := database.Exec(`UPDATE users SET email='other@example.test' WHERE id='00000000-0000-4000-8000-000000000001'`); err != nil {
		t.Fatal(err)
	}
	assertMatches("renee", 0)
	assertMatches("other", 1)
	if _, err := database.Exec(`INSERT INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000002','loser@example.test',4)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE OR REPLACE users SET id='00000000-0000-4000-8000-000000000002',email='winner@example.test' WHERE id='00000000-0000-4000-8000-000000000001'`); err != nil {
		t.Fatal(err)
	}
	assertMatches("other", 0)
	assertMatches("loser", 0)
	assertMatches("winner", 1)
	if _, err := database.Exec(`INSERT INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000003','reused@example.test',5)`); err != nil {
		t.Fatal(err)
	}
	assertMatches("reused", 1)
	if _, err := database.Exec(`INSERT OR REPLACE INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000004','reused@example.test',6)`); err != nil {
		t.Fatal(err)
	}
	assertMatches("reused", 1)
	if err := database.Get(&indexedRows, `SELECT count(*) FROM "`+base+`_fts"`); err != nil {
		t.Fatal(err)
	}
	if indexedRows != 2 {
		t.Fatalf("secondary replacement left %d indexed rows, want 2", indexedRows)
	}
	if _, err := database.Exec(`INSERT OR IGNORE INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000005','reused@example.test',7)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE OR IGNORE users SET email='reused@example.test' WHERE id='00000000-0000-4000-8000-000000000002'`); err != nil {
		t.Fatal(err)
	}
	assertMatches("winner", 1)
	assertMatches("reused", 1)
	if _, err := database.Exec(`INSERT OR REPLACE INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000004','fresh@example.test',8)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000005','reused@example.test',9)`); err != nil {
		t.Fatal(err)
	}
	assertMatches("fresh", 1)
	assertMatches("reused", 1)
	independentWriter, _, err := provider.Open(context.Background(), databasePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := independentWriter.Exec(`INSERT INTO users(id,email,created_at) VALUES ('00000000-0000-4000-8000-000000000006','Tiếng Việt@example.test',10)`); err != nil {
		independentWriter.Close()
		t.Fatal(err)
	}
	if err := independentWriter.Close(); err != nil {
		t.Fatal(err)
	}
	assertMatches("Tieng Viet", 1)
	if _, err := database.Exec(`INSERT INTO users(rowid,id,email,created_at) VALUES (700,'00000000-0000-4000-8000-000000000007','rowidloser@example.test',11)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT OR REPLACE INTO users(rowid,id,email,created_at) VALUES (700,'00000000-0000-4000-8000-000000000008','rowidvictor@example.test',12)`); err != nil {
		t.Fatal(err)
	}
	assertMatches("rowidloser", 0)
	assertMatches("rowidvictor", 1)
	if _, err := database.Exec(`INSERT INTO users(rowid,id,email,created_at) VALUES (701,'00000000-0000-4000-8000-000000000009','update source@example.test',13),(702,'00000000-0000-4000-8000-000000000010','update victim@example.test',14)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE OR REPLACE users SET rowid=702,email='update survivor@example.test' WHERE id='00000000-0000-4000-8000-000000000009'`); err != nil {
		t.Fatal(err)
	}
	assertMatches("source", 0)
	assertMatches("victim", 0)
	assertMatches("survivor", 1)
	var ownerRows, keyRows, fullTextRows int
	if err := database.Get(&ownerRows, `SELECT count(*) FROM users`); err != nil {
		t.Fatal(err)
	}
	if err := database.Get(&keyRows, `SELECT count(*) FROM "`+base+`_keys"`); err != nil {
		t.Fatal(err)
	}
	if err := database.Get(&fullTextRows, `SELECT count(*) FROM "`+base+`_fts"`); err != nil {
		t.Fatal(err)
	}
	if keyRows != ownerRows || fullTextRows != ownerRows {
		t.Fatalf("rowid replacements drifted full-text storage: owners=%d keys=%d index=%d", ownerRows, keyRows, fullTextRows)
	}
	if _, err := database.Exec(`DELETE FROM users`); err != nil {
		t.Fatal(err)
	}
	assertMatches("winner", 0)
	assertMatches("reused", 0)
	for _, testCase := range []struct {
		name   string
		mutate []string
		want   providerdrift.Object
	}{
		{name: "extra fts table", mutate: []string{`CREATE VIRTUAL TABLE app_fts USING fts5(x)`}, want: providerdrift.Object{Type: "table", Name: "app_fts", Table: "app_fts"}},
		{name: "missing fts storage", mutate: []string{`DROP TABLE "` + base + `_fts"`}, want: providerdrift.Object{Type: "table", Name: base + "_fts", Table: base + "_fts"}},
		{name: "missing key sidecar", mutate: []string{`DROP TABLE "` + base + `_keys"`}, want: providerdrift.Object{Type: "table", Name: base + "_keys", Table: base + "_keys"}},
		{name: "missing fts shadow table", mutate: []string{`DROP TABLE "` + base + `_fts_config"`}, want: providerdrift.Object{Type: "table", Name: base + "_fts_config", Table: base + "_fts"}},
		{name: "missing delete trigger", mutate: []string{`DROP TRIGGER "` + base + `_ad"`}, want: providerdrift.Object{Type: "trigger", Name: base + "_ad", Table: "users"}},
		{name: "altered delete trigger", mutate: []string{`DROP TRIGGER "` + base + `_ad"`, `CREATE TRIGGER "` + base + `_ad" AFTER DELETE ON "users" BEGIN SELECT 1; END`}, want: providerdrift.Object{Type: "trigger", Name: base + "_ad", Table: "users"}},
	} {
		t.Run("drift "+testCase.name, func(t *testing.T) {
			driftDatabase, _, err := provider.Open(context.Background(), filepath.Join(t.TempDir(), "drift.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer driftDatabase.Close()
			if err := provider.ApplyInitial(context.Background(), driftDatabase, schema); err != nil {
				t.Fatal(err)
			}
			for _, statement := range testCase.mutate {
				if _, err := driftDatabase.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			_, err = provider.Introspect(context.Background(), driftDatabase, schema)
			if err == nil {
				t.Fatal("drifted full-text catalog was accepted")
			}
			object, ok := providerdrift.Inspect(err)
			if !ok || object != testCase.want {
				t.Fatalf("drift object=%#v ok=%t want=%#v err=%v", object, ok, testCase.want, err)
			}
		})
	}
}

func TestDetailedCatalogDriftCarriesObjectIdentity(t *testing.T) {
	provider := New()
	schema, err := provider.Lower(context.Background(), socialModelIR(), physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tables := make(map[ir.ModelID]physical.PhysicalTable, len(schema.Tables))
	for _, table := range schema.Tables {
		tables[table.ID] = table
	}
	posts := findTable(schema, "posts")
	for _, testCase := range []struct {
		name   string
		setup  func(*sqlx.DB) error
		check  func(*sqlx.DB) error
		object providerdrift.Object
	}{
		{
			name: "column",
			setup: func(database *sqlx.DB) error {
				if err := provider.ApplyInitial(context.Background(), database, schema); err != nil {
					return err
				}
				_, err := database.Exec(`ALTER TABLE posts ADD COLUMN unexpected TEXT`)
				return err
			},
			check:  func(database *sqlx.DB) error { return inspectColumns(context.Background(), database, posts) },
			object: providerdrift.Object{Type: "column", Name: "unexpected", Table: "posts"},
		},
		{
			name: "foreign key",
			setup: func(database *sqlx.DB) error {
				_, err := database.Exec(`CREATE TABLE posts (tenant_id TEXT NOT NULL, id TEXT NOT NULL, author_id TEXT NOT NULL)`)
				return err
			},
			check: func(database *sqlx.DB) error {
				return inspectForeignKeys(context.Background(), database, posts, tables)
			},
			object: providerdrift.Object{Type: "table", Name: "posts", Table: "posts"},
		},
		{
			name: "index",
			setup: func(database *sqlx.DB) error {
				if err := provider.ApplyInitial(context.Background(), database, schema); err != nil {
					return err
				}
				_, err := database.Exec(`DROP INDEX idx_posts_author`)
				return err
			},
			check:  func(database *sqlx.DB) error { return inspectIndexes(context.Background(), database, posts) },
			object: providerdrift.Object{Type: "index", Name: "idx_posts_author", Table: "posts"},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			database, _, err := provider.Open(context.Background(), filepath.Join(t.TempDir(), "drift.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if err := testCase.setup(database); err != nil {
				t.Fatal(err)
			}
			err = testCase.check(database)
			if err == nil {
				t.Fatal("drifted catalog was accepted")
			}
			object, ok := providerdrift.Inspect(err)
			if !ok || object != testCase.object {
				t.Fatalf("drift object=%#v ok=%t want=%#v err=%v", object, ok, testCase.object, err)
			}
		})
	}
}

func TestReviewedSemanticSnapshotReplaysLegacyShadowShape(t *testing.T) {
	provider := New()
	model := socialModelIR()
	payload, err := semanticcontract.Encode(semanticcontract.Index{Name: "related", Space: "content", Dimensions: 3, Fields: []string{id(21)}, Metric: "cosine"})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: ir.ExtensionID(id(70)), Provider: ir.SQLite, Version: semanticcontract.Version, Owner: ir.ObjectID(id(2)), Kind: semanticcontract.IndexKind, Payload: payload})
	schema, err := provider.Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	legacy := schema
	legacy.Extensions = append([]physical.Extension(nil), schema.Extensions...)
	legacy.Extensions[0].Attributes = nil
	for _, attribute := range schema.Extensions[0].Attributes {
		if attribute.Name != "identity" && attribute.Name != "state_version" {
			legacy.Extensions[0].Attributes = append(legacy.Extensions[0].Attributes, attribute)
		}
	}
	if _, err := provider.renderInitial(legacy); err == nil {
		t.Fatal("ordinary rendering accepted a legacy semantic extension")
	}
	script, err := provider.renderReviewedInitialSnapshot(reviewedInitialSnapshot{schema: legacy})
	if err != nil {
		t.Fatal(err)
	}
	base := "_golem_semantic_" + id(70)
	if !strings.Contains(script.SQL(), `CREATE TABLE "`+base+`_state"`) || !strings.Contains(script.SQL(), `CREATE VIRTUAL TABLE "`+base+`_vec"`) {
		t.Fatalf("legacy semantic storage is absent:\n%s", script.SQL())
	}
	if strings.Contains(script.SQL(), base+"_state_identity") || strings.Contains(script.SQL(), base+"_state_stale") {
		t.Fatalf("legacy replay invented current state indexes:\n%s", script.SQL())
	}
}

func TestLowerRenderApplyIntrospectRoundTrip(t *testing.T) {
	provider := New()
	model := socialModelIR()
	schema, err := provider.Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(schema.System.Objects) != 5 || !hasSystemObject(schema.System, physical.SystemOutbox) || !hasSystemObject(schema.System, physical.SystemOutboxDelivery) || !hasSystemObject(schema.System, physical.SystemUpsertGuard) {
		t.Fatalf("system objects=%#v; want ledger+lock+outbox+outbox-delivery+upsert-guard", schema.System.Objects)
	}
	script, err := provider.RenderInitial(schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`CREATE TABLE "users"`, `CONSTRAINT "pk_users" PRIMARY KEY`, `json_valid(`, `CREATE INDEX "idx_posts_author"`, `CREATE TABLE "_golem_migrations"`, `CREATE TABLE "_golem_outbox"`, `CREATE INDEX "_golem_outbox_pending"`, `CREATE TABLE "_golem_outbox_delivery"`, `CREATE INDEX "_golem_outbox_delivery_pending"`, `CREATE TABLE "_golem_upsert_guard" ("guard_token" BLOB NOT NULL, PRIMARY KEY ("guard_token")) STRICT`} {
		if !strings.Contains(script.SQL(), fragment) {
			t.Errorf("DDL missing %q:\n%s", fragment, script.SQL())
		}
	}
	if strings.Contains(script.SQL(), "UNQUOTED_SENTINEL") {
		t.Fatal("unexpected raw SQL")
	}

	database, report, err := provider.Open(context.Background(), filepath.Join(t.TempDir(), "social.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if !report.ForeignKeys || !report.JSON1 || !report.GeneratedColumns || report.Version.Major < 3 {
		t.Fatalf("capabilities=%#v", report)
	}
	assertTwoConnectionsForeignKeys(t, database)
	if err := provider.ApplyInitial(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
	actual, err := provider.Introspect(context.Background(), database, schema)
	if err != nil {
		t.Fatal(err)
	}
	wantFingerprint, _ := physical.PhysicalFingerprint(schema)
	gotFingerprint, _ := physical.PhysicalFingerprint(actual)
	if gotFingerprint != wantFingerprint {
		t.Fatalf("fingerprint=%s want %s", gotFingerprint, wantFingerprint)
	}
	wantSystem, _ := physical.SystemFingerprint(schema.Provider, schema.System)
	gotSystem, _ := physical.SystemFingerprint(actual.Provider, actual.System)
	if gotSystem != wantSystem {
		t.Fatal("system fingerprint mismatch")
	}

	if _, err := database.Exec(`INSERT INTO "users" ("id","email","enabled","created_at") VALUES ('00000000-0000-0000-0000-000000000001','a@example.test',2,0)`); err == nil {
		t.Fatal("synthetic boolean check accepted 2")
	}
	if _, err := database.Exec(`INSERT INTO "users" ("id","email","enabled","created_at") VALUES ('00000000-0000-0000-0000-000000000001','a@example.test',1,X'00')`); err == nil {
		t.Fatal("STRICT table accepted BLOB in DateTime INTEGER storage")
	}
	if _, err := database.Exec(`DROP INDEX "idx_posts_author"`); err != nil {
		t.Fatal(err)
	}
	if err := provider.Verify(context.Background(), database, schema); err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("index drift verification error=%v", err)
	}
	for _, statement := range script.statements {
		if strings.HasPrefix(statement, `CREATE INDEX "idx_posts_author"`) {
			if _, err := database.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := database.Exec(`ALTER TABLE "users" ADD COLUMN "drift" TEXT`); err != nil {
		t.Fatal(err)
	}
	if err := provider.Verify(context.Background(), database, schema); err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("drift verification error=%v", err)
	}
}

func TestLowerProjectsOnlyDeclaredOptimisticConcurrencyField(t *testing.T) {
	model := socialModelIR()
	field := ir.FieldID(id(60))
	model.Models[1].Fields = append(model.Models[1].Fields, scalar(field, "Version", "version", 8, ir.LogicalTypeIR{Kind: ir.TypeInt64}, false, nil))
	model.Models[1].OptimisticConcurrency = &field
	schema, err := New().Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	table := findTable(schema, "posts")
	if table.OptimisticConcurrency == nil || *table.OptimisticConcurrency != field {
		t.Fatalf("physical concurrency = %v; want %s", table.OptimisticConcurrency, field)
	}
	column := findColumn(table, "version")
	if column.Storage != (physical.StorageType{Kind: physical.StorageSQLiteInteger}) || column.Nullable || column.Default.Kind != physical.DefaultNone {
		t.Fatalf("concurrency column = %#v", column)
	}
	model.Models[1].OptimisticConcurrency = nil
	schema, err = New().Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if table := findTable(schema, "posts"); table.OptimisticConcurrency != nil {
		t.Fatalf("undeclared version-like field was inferred: %v", table.OptimisticConcurrency)
	}
}

func TestLowerRejectsLogicalInt32OptimisticConcurrencyDespiteSQLiteIntegerStorage(t *testing.T) {
	model := socialModelIR()
	field := ir.FieldID(id(60))
	model.Models[1].Fields = append(model.Models[1].Fields, scalar(field, "Version", "version", 8, ir.LogicalTypeIR{Kind: ir.TypeInt32}, false, nil))
	model.Models[1].OptimisticConcurrency = &field
	if _, err := New().Lower(context.Background(), model, physical.LowerOptions{}); err == nil || !strings.Contains(err.Error(), "logical type int64") {
		t.Fatalf("SQLite lower accepted logical int32 concurrency field: %v", err)
	}
}

func TestPublicSQLiteRenderInitialRefusesHistoricalV1(t *testing.T) {
	schema, err := New().Lower(context.Background(), socialModelIR(), physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	schema.Version, schema.CanonicalVersion = 1, 1
	if _, err := New().RenderInitial(schema); err == nil || !strings.Contains(err.Error(), "got 1, want") {
		t.Fatalf("public RenderInitial accepted historical v1: %v", err)
	}
	if _, err := New().Introspect(context.Background(), nil, schema); err == nil || !strings.Contains(err.Error(), "got 1, want") {
		t.Fatalf("public Introspect did not refuse historical v1 before database work: %v", err)
	}
	if err := New().ApplyInitial(context.Background(), nil, schema); err == nil || !strings.Contains(err.Error(), "got 1, want") {
		t.Fatalf("public ApplyInitial did not refuse historical v1 before database work: %v", err)
	}
}

func hasSystemObject(system physical.SystemSchema, kind physical.SystemObjectKind) bool {
	for _, object := range system.Objects {
		if object.Kind == kind {
			return true
		}
	}
	return false
}

func TestLowerAndRenderAreDeterministicUnderShuffle(t *testing.T) {
	provider := New()
	first := socialModelIR()
	second := socialModelIR()
	reverse(second.Models)
	reverse(second.Enums)
	reverse(second.Relations)
	for index := range second.Models {
		reverse(second.Models[index].Fields)
		reverse(second.Models[index].Uniques)
		reverse(second.Models[index].Indexes)
	}
	a, err := provider.Lower(context.Background(), first, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := provider.Lower(context.Background(), second, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	af, _ := physical.PhysicalFingerprint(a)
	bf, _ := physical.PhysicalFingerprint(b)
	if af != bf {
		t.Fatalf("shuffle fingerprints differ %s %s", af, bf)
	}
	as, _ := provider.RenderInitial(a)
	bs, _ := provider.RenderInitial(b)
	if as.SQL() != bs.SQL() {
		t.Fatalf("shuffle DDL differs")
	}
}

func TestSystemRegistryIDsDoNotDependOnApplicationSchema(t *testing.T) {
	first := socialModelIR()
	second := socialModelIR()
	second.Schema.ID = ir.SchemaID(id(98))
	second.Schema.StableName = "another"
	a, err := New().Lower(context.Background(), first, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New().Lower(context.Background(), second, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for index := range a.System.Objects {
		if a.System.Objects[index].ID != b.System.Objects[index].ID {
			t.Fatalf("system ID depends on application schema: %s != %s", a.System.Objects[index].ID, b.System.Objects[index].ID)
		}
	}
}

func TestLowerPreservesTemporalAndListSemantics(t *testing.T) {
	schema, err := New().Lower(context.Background(), socialModelIR(), physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	users := findTable(schema, "users")
	if findColumn(users, "event_time").Storage.Kind != physical.StorageSQLiteText {
		t.Fatal("Time must use canonical TEXT")
	}
	identities := map[string]bool{}
	for _, check := range users.Checks {
		if check.Expression.Symbol != nil {
			identities[check.Expression.Symbol.Identity] = true
		}
	}
	for _, identity := range []string{"sqlite.check.time-canonical", "sqlite.check.datetime-precision", "sqlite.check.json-array"} {
		if !identities[identity] {
			t.Errorf("missing %s", identity)
		}
	}
	bad := socialModelIR()
	list := findLogicalField(&bad, "User", "Scores")
	list.Scalar.Type.Element = &ir.LogicalTypeIR{Kind: ir.TypeBytes}
	if _, err := New().Lower(context.Background(), bad, physical.LowerOptions{}); err == nil || !strings.Contains(err.Error(), "scalar-list element") {
		t.Fatalf("invalid list error=%v", err)
	}
}

func TestGeneratedExpressionAndPartialExpressionIndexRender(t *testing.T) {
	model := socialModelIR()
	users := &model.Models[0]
	email := users.Fields[1]
	enabled := users.Fields[2]
	generatedID := ir.FieldID(id(19))
	indexID := ir.IndexID(id(46))
	emailExpr := schemaField(email.ID, email.Scalar.Type, email.Scalar.Nullable)
	lowerExpr := ir.SchemaExprIR{Kind: ir.SchemaExprFunction, ResultType: email.Scalar.Type, Symbol: &ir.SchemaSymbolRef{Identity: "golem.schema.function.lower.v1", Kind: ir.SchemaSymbolFunction, Name: "lower", Version: 1, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true}, Operands: []ir.SchemaExprIR{emailExpr}, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true, ReferencedFields: []ir.FieldID{email.ID}}
	users.Fields = append(users.Fields, ir.FieldIR{ID: generatedID, GoName: "SearchEmail", DeclarationOrder: uint32(len(users.Fields)), Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Column: "search_email", Type: email.Scalar.Type, DatabaseReadOnly: true, Generation: &ir.GeneratedColumnIR{Expr: lowerExpr, Storage: ir.GeneratedStored, Provider: ir.ProviderScopePortable}}})
	enabledExpr := schemaField(enabled.ID, enabled.Scalar.Type, enabled.Scalar.Nullable)
	literal := ir.TypedLiteralIR{Kind: ir.LiteralBool, Canonical: "true"}
	literalExpr := ir.SchemaExprIR{Kind: ir.SchemaExprLiteral, ResultType: enabled.Scalar.Type, Literal: &literal, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true}
	predicate := ir.SchemaPredicateIR{Kind: ir.SchemaPredicateOperator, ResultType: ir.LogicalTypeIR{Kind: ir.TypeBool}, Symbol: &ir.SchemaSymbolRef{Identity: "golem.schema.predicate.equal.v1", Kind: ir.SchemaSymbolOperator, Name: "eq", Version: 1, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true}, ExpressionOperands: []ir.SchemaExprIR{enabledExpr, literalExpr}, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true, ReferencedFields: []ir.FieldID{enabled.ID}}
	users.Indexes = append(users.Indexes, ir.IndexIR{ID: indexID, ModelID: users.ID, PhysicalName: "idx_users_lower_email", Method: ir.IndexBTree, Keys: []ir.IndexKeyIR{{Expr: &lowerExpr, Direction: ir.SortAsc, Nulls: ir.NullsDefault}}, Predicate: &predicate, Provider: ir.ProviderScopePortable})
	schema, err := New().Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	script, err := New().RenderInitial(schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"search_email" TEXT NOT NULL GENERATED ALWAYS AS (lower("email")) STORED`, `CREATE INDEX "idx_users_lower_email"`, `WHERE ("enabled" = 1)`} {
		if !strings.Contains(script.SQL(), fragment) {
			t.Errorf("missing %q:\n%s", fragment, script.SQL())
		}
	}
	database, _, err := New().Open(context.Background(), filepath.Join(t.TempDir(), "generated.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := New().ApplyInitial(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
}

func TestParserNormalizesFormattingAndRejectsNonGrammar(t *testing.T) {
	a, err := parseDDL(`CREATE TABLE "items" ("id" INTEGER NOT NULL, CONSTRAINT "pk_items" PRIMARY KEY ("id"))`)
	if err != nil {
		t.Fatal(err)
	}
	b, err := parseDDL("create table \"items\"(\"id\" integer not null,constraint \"pk_items\" primary key(\"id\"))")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("formatting changed AST:\n%#v\n%#v", a, b)
	}
	if _, err := parseDDL(`DROP TABLE "items"`); err == nil {
		t.Fatal("DROP accepted by closed parser")
	}
	if _, err := parseDDL(`CREATE TABLE "items ("id" INTEGER)`); err == nil {
		t.Fatal("unterminated identifier accepted")
	}
	if _, err := parseDDL(`CREATE TABLE "items" ("value" TEXT DEFAULT 'oops)`); err == nil {
		t.Fatal("unterminated literal accepted")
	}
}

func TestOpenRejectsCallerPragmaOverrides(t *testing.T) {
	for _, dataSourceName := range []string{
		":memory:",
		"file:test.db?_pragma=foreign_keys(0)",
		"file:test.db?_%70ragma=foreign%5fkeys(0)",
		"file:test.db?_pragma=BUSY%5fTIMEOUT%3d1",
		"file:test.db?_txlock=deferred",
		"file:test.db?_%74xlock=exclusive",
		"file:private?mode=memory",
		"file:private?mo%64e=mem%6fry",
		"file:?mode=memory&cache=shared",
		"file://?mode=memory&cache=shared",
		"file::memory:?cache=shared",
		"file::memory:?mode=memory&cache=shared",
		"file:shared?mode=memory&cache=shared#fragment",
		"file:private?mode=memory&cache=private&cache=shared",
	} {
		if _, _, err := New().Open(context.Background(), dataSourceName); err == nil {
			t.Fatalf("unsafe caller DSN %q accepted", dataSourceName)
		}
	}

	configured, err := configureDataSourceName("file:shared?mo%64e=mem%6fry&ca%63he=sha%72ed")
	if err != nil {
		t.Fatalf("encoded named shared-memory DSN rejected: %v", err)
	}
	if !strings.HasSuffix(configured, "&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate") {
		t.Fatalf("provider parameters are not canonical: %q", configured)
	}
}

func TestOpenPreservesDefaultRecursiveTriggerBehavior(t *testing.T) {
	database, _, err := New().Open(context.Background(), filepath.Join(t.TempDir(), "recursive-triggers.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, statement := range []string{
		`CREATE TABLE items(id INTEGER PRIMARY KEY, revision INTEGER NOT NULL) STRICT`,
		`CREATE TRIGGER items_au AFTER UPDATE ON items BEGIN UPDATE items SET revision=revision+1 WHERE id=NEW.id; END`,
		`INSERT INTO items VALUES(1,0)`,
		`UPDATE items SET revision=1 WHERE id=1`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	var revision int
	if err := database.Get(&revision, `SELECT revision FROM items WHERE id=1`); err != nil || revision != 2 {
		t.Fatalf("revision=%d error=%v", revision, err)
	}
}

func TestSQLiteForeignKeySetDefaultAndMatchSimple(t *testing.T) {
	model := socialModelIR()
	model.Relations[0].ForeignKey.OnDelete = ir.ActionSetDefault
	defaultAuthor := ir.TypedLiteralIR{Kind: ir.LiteralUUID, Canonical: "00000000-0000-0000-0000-000000000000"}
	for modelIndex := range model.Models {
		for fieldIndex := range model.Models[modelIndex].Fields {
			field := &model.Models[modelIndex].Fields[fieldIndex]
			if field.ID == ir.FieldID(id(23)) {
				field.Scalar.Default = &ir.DefaultIR{Kind: ir.DefaultLiteral, Producer: ir.ProducerDatabase, Literal: &defaultAuthor}
			}
		}
	}
	schema, err := New().Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	script, err := New().RenderInitial(schema)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script.SQL(), "ON DELETE SET DEFAULT") {
		t.Fatalf("SET DEFAULT action not rendered:\n%s", script.SQL())
	}
	database, _, err := New().Open(context.Background(), filepath.Join(t.TempDir(), "set-default.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := New().ApplyInitial(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
	if _, err := New().Introspect(context.Background(), database, schema); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteLowerRejectsNonSimpleForeignKeyMatch(t *testing.T) {
	model := socialModelIR()
	model.Relations[0].ForeignKey.Match = "full"
	_, err := New().Lower(context.Background(), model, physical.LowerOptions{})
	if err == nil || !strings.Contains(err.Error(), "requires MATCH SIMPLE") {
		t.Fatalf("got error %v, want MATCH SIMPLE refusal", err)
	}
}

func socialModelIR() ir.ModelIR {
	usersID, postsID := ir.ModelID(id(1)), ir.ModelID(id(2))
	statusID := ir.EnumID(id(3))
	scale, precision := uint16(2), uint16(10)
	timePrecision, dateTimePrecision := uint16(3), uint16(6)
	maxEmail, maxBytes := uint32(120), uint32(100)
	schemaWitness := "example.test/Profile"
	listCapability := ir.CapabilityID("scalar-list:json-array:v1")
	userID, emailID, enabledID, scoresID, metaID, createdID, timeID := ir.FieldID(id(11)), ir.FieldID(id(12)), ir.FieldID(id(13)), ir.FieldID(id(14)), ir.FieldID(id(15)), ir.FieldID(id(16)), ir.FieldID(id(17))
	tenantID, postID, authorID, statusFieldID, priceID, dateID, payloadID, smallID := ir.FieldID(id(21)), ir.FieldID(id(22)), ir.FieldID(id(23)), ir.FieldID(id(24)), ir.FieldID(id(25)), ir.FieldID(id(26)), ir.FieldID(id(27)), ir.FieldID(id(28))
	trueLiteral := ir.TypedLiteralIR{Kind: ir.LiteralBool, Canonical: "true"}
	priceLiteral := ir.TypedLiteralIR{Kind: ir.LiteralDecimal, Canonical: "12.34"}
	models := []ir.ModelDeclIR{
		{ID: usersID, LogicalName: "User", Table: ir.TableBindingIR{PhysicalName: "users"}, Fields: []ir.FieldIR{
			scalar(userID, "ID", "id", 0, ir.LogicalTypeIR{Kind: ir.TypeUUID}, false, nil), scalar(emailID, "Email", "email", 1, ir.LogicalTypeIR{Kind: ir.TypeString, MaxLength: &maxEmail}, false, nil), scalar(enabledID, "Enabled", "enabled", 2, ir.LogicalTypeIR{Kind: ir.TypeBool}, false, &ir.DefaultIR{Kind: ir.DefaultLiteral, Producer: ir.ProducerDatabase, Literal: &trueLiteral}),
			scalar(scoresID, "Scores", "scores", 3, ir.LogicalTypeIR{Kind: ir.TypeScalarList, Element: &ir.LogicalTypeIR{Kind: ir.TypeInt64}, Capability: &listCapability}, true, nil), scalar(metaID, "Meta", "meta", 4, ir.LogicalTypeIR{Kind: ir.TypeJSON, JSONSchemaID: &schemaWitness}, true, nil), scalar(createdID, "CreatedAt", "created_at", 5, ir.LogicalTypeIR{Kind: ir.TypeDateTime, Precision: &dateTimePrecision}, false, &ir.DefaultIR{Kind: ir.DefaultNow, Producer: ir.ProducerApplication}), scalar(timeID, "EventTime", "event_time", 6, ir.LogicalTypeIR{Kind: ir.TypeTime, Precision: &timePrecision}, true, nil),
		}, PrimaryKey: &ir.KeyIR{ID: ir.KeyID(id(31)), Kind: ir.KeyPrimary, PhysicalName: "pk_users", Fields: []ir.FieldID{userID}}, Uniques: []ir.KeyIR{{ID: ir.KeyID(id(32)), Kind: ir.KeyUnique, PhysicalName: "uq_users_email", Fields: []ir.FieldID{emailID}}}},
		{ID: postsID, LogicalName: "Post", Table: ir.TableBindingIR{PhysicalName: "posts"}, Fields: []ir.FieldIR{
			scalar(tenantID, "TenantID", "tenant_id", 0, ir.LogicalTypeIR{Kind: ir.TypeString}, false, nil), scalar(postID, "ID", "id", 1, ir.LogicalTypeIR{Kind: ir.TypeString}, false, nil), scalar(authorID, "AuthorID", "author_id", 2, ir.LogicalTypeIR{Kind: ir.TypeUUID}, false, nil), scalar(statusFieldID, "Status", "status", 3, ir.LogicalTypeIR{Kind: ir.TypeEnum, EnumID: &statusID}, false, nil), scalar(priceID, "Price", "price", 4, ir.LogicalTypeIR{Kind: ir.TypeDecimal, Precision: &precision, Scale: &scale}, false, &ir.DefaultIR{Kind: ir.DefaultLiteral, Producer: ir.ProducerDatabase, Literal: &priceLiteral}), scalar(dateID, "EventDate", "event_date", 5, ir.LogicalTypeIR{Kind: ir.TypeDate}, true, nil), scalar(payloadID, "Payload", "payload", 6, ir.LogicalTypeIR{Kind: ir.TypeBytes, MaxLength: &maxBytes}, true, nil), scalar(smallID, "Small", "small", 7, ir.LogicalTypeIR{Kind: ir.TypeInt16}, true, nil),
		}, PrimaryKey: &ir.KeyIR{ID: ir.KeyID(id(33)), Kind: ir.KeyPrimary, PhysicalName: "pk_posts", Fields: []ir.FieldID{tenantID, postID}}, Indexes: []ir.IndexIR{{ID: ir.IndexID(id(41)), ModelID: postsID, PhysicalName: "idx_posts_author", Method: ir.IndexBTree, Keys: []ir.IndexKeyIR{{Column: &authorID, Direction: ir.SortDesc, Nulls: ir.NullsDefault}}, Provider: ir.ProviderScopePortable}}},
	}
	fkID := ir.ForeignKeyID(id(51))
	relation := ir.RelationIR{ID: ir.RelationID(id(50)), SourceModel: postsID, TargetModel: usersID, SourceField: ir.FieldID(id(29)), LocalFields: []ir.FieldID{authorID}, RemoteFields: []ir.FieldID{userID}, ForeignKey: &ir.ForeignKeyIR{ID: fkID, PhysicalName: "fk_posts_author", OnUpdate: ir.ActionNoAction, OnDelete: ir.ActionCascade, Match: ir.MatchSimple, Deferrable: ir.NotDeferrable}}
	return ir.ModelIR{FormatVersion: ir.ModelFormatVersion, Schema: ir.SchemaIdentityIR{ID: ir.SchemaID(id(99)), StableName: "social"}, Providers: []ir.Provider{ir.SQLite, ir.PostgreSQL}, Enums: []ir.EnumIR{{ID: statusID, LogicalName: "Status", Values: []ir.EnumValueIR{{ID: ir.EnumValueID(id(61)), WireValue: "draft"}, {ID: ir.EnumValueID(id(62)), WireValue: "published"}}}}, Models: models, Relations: []ir.RelationIR{relation}}
}

func scalar(fieldID ir.FieldID, goName, column string, order uint32, typ ir.LogicalTypeIR, nullable bool, defaultValue *ir.DefaultIR) ir.FieldIR {
	return ir.FieldIR{ID: fieldID, GoName: goName, DeclarationOrder: order, Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Column: ir.SQLIdentifier(column), Type: typ, Nullable: nullable, Default: defaultValue}}
}
func schemaField(fieldID ir.FieldID, typ ir.LogicalTypeIR, nullable bool) ir.SchemaExprIR {
	return ir.SchemaExprIR{Kind: ir.SchemaExprField, ResultType: typ, Nullable: nullable, Field: &fieldID, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true, ReferencedFields: []ir.FieldID{fieldID}}
}
func id(value int) string { return fmt.Sprintf("%032x", value) }
func reverse[T any](values []T) {
	for left, right := 0, len(values)-1; left < right; left, right = left+1, right-1 {
		values[left], values[right] = values[right], values[left]
	}
}
func findTable(schema physical.PhysicalSchema, name physical.PhysicalName) physical.PhysicalTable {
	for _, table := range schema.Tables {
		if table.Name == name {
			return table
		}
	}
	panic("table")
}
func findColumn(table physical.PhysicalTable, name physical.PhysicalName) physical.PhysicalColumn {
	for _, column := range table.Columns {
		if column.Name == name {
			return column
		}
	}
	panic("column")
}
func findLogicalField(model *ir.ModelIR, logicalModel, goName string) *ir.FieldIR {
	for mi := range model.Models {
		if model.Models[mi].LogicalName == logicalModel {
			for fi := range model.Models[mi].Fields {
				if model.Models[mi].Fields[fi].GoName == goName {
					return &model.Models[mi].Fields[fi]
				}
			}
		}
	}
	panic("field")
}

type connectionGetter interface {
	GetContext(context.Context, any, string, ...any) error
	Close() error
}

func assertTwoConnectionsForeignKeys(t *testing.T, database interface {
	Connx(context.Context) (*sqlx.Conn, error)
}) {
	t.Helper()
	ctx := context.Background()
	a, err := database.Connx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := database.Connx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, connection := range []*sqlx.Conn{a, b} {
		var enabled int
		if err := connection.GetContext(ctx, &enabled, "PRAGMA foreign_keys"); err != nil || enabled != 1 {
			t.Fatalf("foreign_keys=%d err=%v", enabled, err)
		}
	}
}
