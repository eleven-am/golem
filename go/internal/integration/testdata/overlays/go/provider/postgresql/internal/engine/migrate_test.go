package postgresql

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	fulltextstorage "github.com/eleven-am/golem/go/internal/fulltext/storage"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

func TestPlanIncrementalRendersReviewedPostgreSQLBaseline(t *testing.T) {
	provider := New()
	before, err := provider.Lower(context.Background(), fixtureModel(), physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	before = postgresqlMigrationBefore(t, before)
	after := postgresqlMigrationAfter(t, before)
	entry := reviewedPostgreSQLEntry(t, "002_baseline", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	sql := plan.SQL()
	for _, fragment := range []string{
		`ALTER TABLE "reviewed"."posts" RENAME TO "posts_v2"`,
		`ALTER TABLE "reviewed"."posts_v2" RENAME COLUMN "title" TO "headline"`,
		`ALTER TABLE "reviewed"."posts_v2" ADD COLUMN "note" text`,
		`ALTER TABLE "reviewed"."posts_v2" ALTER COLUMN "amount" DROP NOT NULL`,
		`ALTER TABLE "reviewed"."posts_v2" ALTER COLUMN "amount" SET DEFAULT 1.0000`,
		`ALTER TABLE "reviewed"."posts_v2" ALTER COLUMN "day" DROP DEFAULT`,
		`ALTER TABLE "reviewed"."posts_v2" DROP COLUMN "metadata"`,
		`ALTER TABLE "reviewed"."posts_v2" ADD CONSTRAINT "uq_posts_headline" UNIQUE ("headline")`,
		`ALTER TABLE "reviewed"."posts_v2" DROP CONSTRAINT`,
		`ALTER TABLE "reviewed"."posts_v2" ADD CONSTRAINT "fk_posts_author" FOREIGN KEY`,
		`CREATE INDEX "idx_posts_headline" ON "reviewed"."posts_v2"`,
		`DROP INDEX "reviewed"."idx_posts_old"`,
		`ALTER INDEX "reviewed"."idx_posts_created" RENAME TO "idx_posts_created_v2"`,
		`CREATE TABLE "reviewed"."audit_log"`,
		`DROP TABLE "reviewed"."obsolete"`,
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("migration SQL missing %q:\n%s", fragment, sql)
		}
	}
	if strings.Contains(sql, `CREATE INDEX "reviewed".`) {
		t.Fatalf("CREATE INDEX name was illegally schema-qualified:\n%s", sql)
	}
	if strings.Contains(strings.ToLower(sql), "search_path") {
		t.Fatalf("migration SQL depends on search_path:\n%s", sql)
	}
}

func TestPlanIncrementalInitializesEveryConcurrencyValueToExactlyOne(t *testing.T) {
	provider := New()
	before, err := provider.Lower(context.Background(), fixtureModel(), physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	after := normalizePostgreSQLMigrationSchema(t, before)
	field := ir.FieldID(id(60))
	for index := range after.Tables {
		if after.Tables[index].Name != "posts" {
			continue
		}
		after.Tables[index].Columns = append(after.Tables[index].Columns, physical.PhysicalColumn{ID: field, Name: "version", Ordinal: uint32(len(after.Tables[index].Columns)), Storage: physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}})
		value := field
		after.Tables[index].OptimisticConcurrency = &value
	}
	after = normalizePostgreSQLMigrationSchema(t, after)
	entry := reviewedPostgreSQLEntry(t, "002_concurrency", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	sql := plan.SQL()
	update := `UPDATE "reviewed"."posts" SET "version" = 1`
	if !strings.Contains(sql, update) || strings.Contains(sql, update+" WHERE") {
		t.Fatalf("concurrency initialization must overwrite every existing row exactly once:\n%s", sql)
	}
	if strings.Contains(sql, `ADD COLUMN "version" bigint DEFAULT`) || strings.Contains(sql, `ADD COLUMN "version" bigint NOT NULL`) {
		t.Fatalf("staged concurrency ADD COLUMN invented a DB default or premature NOT NULL:\n%s", sql)
	}
	found := false
	for _, step := range plan.steps {
		if step.postcondition == nil {
			continue
		}
		found = true
		if step.postcondition.kind != postconditionConcurrencyExactlyOne {
			t.Fatalf("postcondition kind=%d, want typed exact-one invariant", step.postcondition.kind)
		}
		predicate, predicateErr := step.postcondition.predicate()
		if predicateErr != nil || predicate != `"version" IS DISTINCT FROM 1` {
			t.Fatalf("exact-one predicate=%q error=%v", predicate, predicateErr)
		}
	}
	if !found {
		t.Fatal("concurrency plan omitted generated exact-one postcondition")
	}
}

func TestHistoricalV1ReviewedInitialIgnoresExtensionMetadataAndBindsSealedFacts(t *testing.T) {
	readSnapshot := func(name string) physical.PhysicalSchema {
		t.Helper()
		raw, err := os.ReadFile("testdata/historical-v1/0001_initial." + name + ".snapshot.json")
		if err != nil {
			t.Fatal(err)
		}
		var schema physical.PhysicalSchema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		return schema
	}
	before := readSnapshot("before")
	after := readSnapshot("after")
	after.Extensions = append(after.Extensions, physical.Extension{
		ID:       ir.ExtensionID(id(996)),
		Provider: ir.PostgreSQL,
		Kind:     "historical.metadata",
		Version:  1,
		Owner:    physical.ObjectRef{Kind: ir.ObjectModel, ModelID: after.Tables[0].ID},
	})
	before, err := physical.NormalizeHistoricalV1(before)
	if err != nil {
		t.Fatal(err)
	}
	after, err = physical.NormalizeHistoricalV1(after)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := migration.DiffHistorical(before, after)
	if err != nil {
		t.Fatal(err)
	}
	beforeFingerprint, err := physical.HistoricalPhysicalFingerprint(before)
	if err != nil {
		t.Fatal(err)
	}
	afterFingerprint, err := physical.HistoricalPhysicalFingerprint(after)
	if err != nil {
		t.Fatal(err)
	}
	entry := migration.ManifestEntry{
		ID: "0001_initial", Operations: plan.Operations, Phases: plan.Phases,
		BeforePhysical: migration.Digest(beforeFingerprint.String()), AfterPhysical: migration.Digest(afterFingerprint.String()),
		BeforeSnapshot: before, AfterSnapshot: after,
	}
	script, err := New().RenderMigration(entry)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/historical-v1/0001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if script.SQL() != string(want) {
		t.Fatal("historical v1 extension metadata changed retained PostgreSQL DDL")
	}
	if strings.Contains(script.SQL(), "CREATE EXTENSION") || strings.Contains(script.SQL(), "_vec") {
		t.Fatal("historical v1 renderer invented current semantic-extension DDL")
	}

	for name, mutate := range map[string]func(*migration.ManifestEntry){
		"before fingerprint": func(value *migration.ManifestEntry) { value.BeforePhysical = migration.Digest(strings.Repeat("0", 64)) },
		"after fingerprint":  func(value *migration.ManifestEntry) { value.AfterPhysical = migration.Digest(strings.Repeat("f", 64)) },
		"provider": func(value *migration.ManifestEntry) {
			value.AfterSnapshot.Provider.Provider = ir.SQLite
		},
	} {
		t.Run(name, func(t *testing.T) {
			forged := entry
			mutate(&forged)
			if _, err := New().RenderMigration(forged); err == nil {
				t.Fatal("forged sealed typed fact was accepted")
			}
		})
	}
}

func TestHistoricalV1PostgreSQLIncrementalRunnerRetainsClosedBaseline(t *testing.T) {
	raw, err := os.ReadFile("testdata/historical-v1/0001_initial.after.snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	var base physical.PhysicalSchema
	if err := json.Unmarshal(raw, &base); err != nil {
		t.Fatal(err)
	}
	base, err = physical.NormalizeHistoricalV1(base)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(value physical.PhysicalSchema) physical.PhysicalSchema {
		t.Helper()
		encoded, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		var result physical.PhysicalSchema
		if unmarshalErr := json.Unmarshal(encoded, &result); unmarshalErr != nil {
			t.Fatal(unmarshalErr)
		}
		return result
	}
	seal := func(before, after physical.PhysicalSchema) migration.ManifestEntry {
		t.Helper()
		before, err = physical.NormalizeHistoricalV1(before)
		if err != nil {
			t.Fatal(err)
		}
		after, err = physical.NormalizeHistoricalV1(after)
		if err != nil {
			t.Fatal(err)
		}
		plan, diffErr := migration.DiffHistorical(before, after)
		if diffErr != nil {
			t.Fatal(diffErr)
		}
		beforeFingerprint, _ := physical.HistoricalPhysicalFingerprint(before)
		afterFingerprint, _ := physical.HistoricalPhysicalFingerprint(after)
		entry := migration.ManifestEntry{ID: "0002_historical", Operations: plan.Operations, Phases: plan.Phases, BeforePhysical: migration.Digest(beforeFingerprint.String()), AfterPhysical: migration.Digest(afterFingerprint.String()), BeforeSnapshot: before, AfterSnapshot: after}
		for _, operation := range plan.Operations {
			if migration.RequiresApproval(operation) {
				entry.Approvals = append(entry.Approvals, migration.Approval{OperationID: operation.ID, Risk: operation.Risk, Before: operation.Before, After: operation.After})
			}
		}
		return entry
	}

	t.Run("rename remains executable", func(t *testing.T) {
		after := clone(base)
		after.Tables[0].Name += "_v2"
		script, err := New().RenderMigration(seal(base, after))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(script.SQL(), " RENAME TO ") {
			t.Fatalf("retained rename SQL=%q", script.SQL())
		}
	})
	t.Run("v1 extensions remain outside runner", func(t *testing.T) {
		before, after := clone(base), clone(base)
		extension := physical.Extension{ID: ir.ExtensionID(id(997)), Provider: ir.PostgreSQL, Kind: "historical.metadata", Version: 1, Owner: physical.ObjectRef{Kind: ir.ObjectModel, ModelID: before.Tables[0].ID}}
		before.Extensions, after.Extensions = []physical.Extension{extension}, []physical.Extension{extension}
		after.Tables[0].Name += "_v2"
		if _, err := New().RenderMigration(seal(before, after)); err == nil || !strings.Contains(err.Error(), "outside the retained v1") {
			t.Fatalf("v1 extension runner error=%v", err)
		}
	})
	t.Run("v1 type rewrite remains refused", func(t *testing.T) {
		after := clone(base)
		changed := false
		for tableIndex := range after.Tables {
			for columnIndex := range after.Tables[tableIndex].Columns {
				column := &after.Tables[tableIndex].Columns[columnIndex]
				if column.Name == "body" {
					column.Storage = physical.StorageType{Kind: physical.StoragePostgreSQLBytea}
					changed = true
				}
			}
		}
		if !changed {
			t.Fatal("fixture body field absent")
		}
		if _, err := New().RenderMigration(seal(base, after)); err == nil || !strings.Contains(err.Error(), "retained v1 automatic") {
			t.Fatalf("v1 type runner error=%v", err)
		}
	})
	t.Run("v1 required add remains refused", func(t *testing.T) {
		after := clone(base)
		after.Tables[0].Columns = append(after.Tables[0].Columns, physical.PhysicalColumn{ID: ir.FieldID(id(998)), Name: "required_new", Ordinal: uint32(len(after.Tables[0].Columns)), Storage: physical.StorageType{Kind: physical.StoragePostgreSQLText}, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}})
		if _, err := New().RenderMigration(seal(base, after)); err == nil || !strings.Contains(err.Error(), "no reviewed default") {
			t.Fatalf("v1 required add runner error=%v", err)
		}
	})
}

func TestHistoricalV1ToV3PostgreSQLRendererRetainsExactV1RepresentationLeg(t *testing.T) {
	entry := socialMigrationEntry(t, "postgresql", "0003_physical_v2")
	if !reviewedPostgreSQLV1RepresentationTransition(entry.BeforeSnapshot, entry.AfterSnapshot) {
		t.Fatal("exact reviewed v1-to-v2 representation transition was refused")
	}
	v3 := entry.AfterSnapshot
	v3.Version, v3.CanonicalVersion = 3, 3
	v3, err := physical.NormalizeHistoricalV3(v3)
	if err != nil {
		t.Fatal(err)
	}
	if !reviewedPostgreSQLV1RepresentationTransition(entry.BeforeSnapshot, v3) {
		t.Fatal("exact reviewed v1-to-v3 representation composition was refused")
	}
	plan, err := migration.DiffReviewed(entry.BeforeSnapshot, v3)
	if err != nil {
		t.Fatal(err)
	}
	composed := migration.ManifestEntry{
		ID: "0003_direct_physical_v3", BeforePhysical: plan.BeforeFingerprint, AfterPhysical: plan.AfterFingerprint,
		BeforeSnapshot: entry.BeforeSnapshot, AfterSnapshot: v3, Operations: plan.Operations, Phases: plan.Phases,
	}
	for _, operation := range plan.Operations {
		if migration.RequiresApproval(operation) {
			composed.Approvals = append(composed.Approvals, migration.Approval{OperationID: operation.ID, Risk: operation.Risk, Before: operation.Before, After: operation.After})
		}
	}
	script, err := New().RenderMigration(composed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script.SQL(), "TYPE character varying") || !strings.Contains(script.SQL(), "DROP CONSTRAINT") {
		t.Fatalf("direct v1-to-v3 renderer omitted exact representation leg:\n%s", script.SQL())
	}

	for _, pair := range []struct{ before, after uint32 }{{1, 1}, {2, 3}, {1, 4}, {2, 2}, {3, 3}} {
		before, after := entry.BeforeSnapshot, v3
		before.Version, before.CanonicalVersion = pair.before, pair.before
		after.Version, after.CanonicalVersion = pair.after, pair.after
		if reviewedPostgreSQLV1RepresentationTransition(before, after) {
			t.Fatalf("unreviewed representation transition %d/%d -> %d/%d accepted", pair.before, pair.before, pair.after, pair.after)
		}
	}
}

func socialMigrationEntry(t *testing.T, provider, id string) migration.ManifestEntry {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "examples", "social", "migrations", provider, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest migration.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, entry := range manifest.Entries {
		if entry.ID == migration.MigrationID(id) {
			return entry
		}
	}
	t.Fatalf("social migration %s/%s is absent", provider, id)
	return migration.ManifestEntry{}
}

func TestPlanIncrementalCreatesSemanticPgvectorStorage(t *testing.T) {
	provider := New()
	model := fixtureModel()
	payload, err := semanticcontract.Encode(semanticcontract.Index{Name: "related", Space: "content", Dimensions: 384, Fields: []string{id(29)}, Metric: "cosine"})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: ir.ExtensionID(id(73)), Provider: ir.PostgreSQL, Version: 1, Owner: ir.ObjectID(id(2)), Kind: semanticcontract.IndexKind, Payload: payload})
	after, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	before := after
	before.Extensions = nil
	before = normalizePostgreSQLMigrationSchema(t, before)
	entry := reviewedPostgreSQLEntry(t, "002_semantic", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	base := "_golem_semantic_" + id(73)
	for _, fragment := range []string{"CREATE EXTENSION IF NOT EXISTS vector", `CREATE TABLE "reviewed"."` + base + `_state"`, `CREATE TABLE "reviewed"."` + base + `_vec"`} {
		if !strings.Contains(plan.SQL(), fragment) {
			t.Fatalf("semantic incremental SQL missing %q:\n%s", fragment, plan.SQL())
		}
	}
	if strings.Contains(plan.SQL(), "USING hnsw") {
		t.Fatalf("exact semantic storage created an unused HNSW index:\n%s", plan.SQL())
	}
}

func TestPlanIncrementalCreatesFullTextStorageAndBackfill(t *testing.T) {
	provider := New()
	model := fixtureModel()
	payload, err := fulltextcontract.Encode(fulltextcontract.Index{Name: "content", Folding: fulltextcontract.FoldingDiacritics, Prefix: []uint8{2, 3}, Fields: []fulltextcontract.Field{{ID: id(29), Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	extensionID := ir.ExtensionID(id(74))
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: extensionID, Provider: ir.PostgreSQL, Version: fulltextcontract.Version, Owner: ir.ObjectID(id(2)), Kind: fulltextcontract.IndexKind, Payload: payload})
	after, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	before := after
	before.Extensions = nil
	before = normalizePostgreSQLMigrationSchema(t, before)
	entry := reviewedPostgreSQLEntry(t, "002_fulltext", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	base := "_golem_fulltext_" + string(extensionID)
	for _, fragment := range []string{
		`CREATE TABLE "reviewed"."` + base + `_fts"`,
		`CREATE INDEX "` + base + `_fts_document"`,
		`SECURITY DEFINER SET search_path TO pg_catalog`,
		`CREATE TRIGGER "` + base + `_ai"`,
		`REVOKE ALL ON FUNCTION "reviewed"."` + base + `_sync"() FROM PUBLIC`,
		`INSERT INTO "reviewed"."` + base + `_fts"`,
	} {
		if !strings.Contains(plan.SQL(), fragment) {
			t.Fatalf("full-text incremental SQL missing %q:\n%s", fragment, plan.SQL())
		}
	}
}

func TestPlanIncrementalDefersNewFullTextUntilGeneratedFieldRecreation(t *testing.T) {
	provider := New()
	model := fixtureModel()
	titleID := ir.FieldID(id(29))
	generatedID := ir.FieldID(id(61))
	setSearchTitle := func(max uint32, appendField bool) {
		t.Helper()
		fieldType := ir.LogicalTypeIR{Kind: ir.TypeString, MaxLength: &max}
		for index := range model.Models[1].Fields {
			if model.Models[1].Fields[index].ID == titleID {
				model.Models[1].Fields[index].Scalar.Type = fieldType
			}
		}
		fieldExpression := ir.SchemaExprIR{Kind: ir.SchemaExprField, ResultType: fieldType, Field: &titleID, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true, ReferencedFields: []ir.FieldID{titleID}}
		lowerExpression := ir.SchemaExprIR{Kind: ir.SchemaExprFunction, ResultType: fieldType, Symbol: &ir.SchemaSymbolRef{Identity: "golem.schema.function.lower.v1", Kind: ir.SchemaSymbolFunction, Name: "lower", Version: 1, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true}, Operands: []ir.SchemaExprIR{fieldExpression}, Provider: ir.ProviderScopePortable, Volatility: ir.SchemaVolatilityImmutable, Deterministic: true, ReferencedFields: []ir.FieldID{titleID}}
		generated := ir.FieldIR{ID: generatedID, GoName: "SearchTitle", DeclarationOrder: 11, Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Column: "search_title", Type: fieldType, DatabaseReadOnly: true, Generation: &ir.GeneratedColumnIR{Expr: lowerExpression, Storage: ir.GeneratedStored, Provider: ir.ProviderScopePortable}}}
		if appendField {
			model.Models[1].Fields = append(model.Models[1].Fields, generated)
			return
		}
		for index := range model.Models[1].Fields {
			if model.Models[1].Fields[index].ID == generatedID {
				model.Models[1].Fields[index] = generated
				return
			}
		}
		t.Fatal("generated search field is absent")
	}
	setSearchTitle(120, true)
	before, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	setSearchTitle(240, false)
	payload, err := fulltextcontract.Encode(fulltextcontract.Index{Name: "content", Folding: fulltextcontract.FoldingNone, Fields: []fulltextcontract.Field{{ID: string(generatedID), Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	extensionID := ir.ExtensionID(id(74))
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: extensionID, Provider: ir.PostgreSQL, Version: fulltextcontract.Version, Owner: ir.ObjectID(id(2)), Kind: fulltextcontract.IndexKind, Payload: payload})
	after, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	entry := reviewedPostgreSQLEntry(t, "002_generated_fulltext", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	sql := plan.SQL()
	addGenerated := strings.Index(sql, `ALTER TABLE "reviewed"."posts" ADD COLUMN "search_title"`)
	createFullText := strings.Index(sql, `CREATE TABLE "reviewed"."_golem_fulltext_`+string(extensionID)+`_fts"`)
	if addGenerated < 0 || createFullText <= addGenerated {
		t.Fatalf("new full-text storage was not delayed until the generated field was restored: add=%d create=%d:\n%s", addGenerated, createFullText, sql)
	}
}

func TestPlanIncrementalDropsFullTextTriggersFromRenamedOwner(t *testing.T) {
	provider := New()
	model := fixtureModel()
	payload, err := fulltextcontract.Encode(fulltextcontract.Index{Name: "content", Folding: fulltextcontract.FoldingNone, Fields: []fulltextcontract.Field{{ID: id(29), Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: ir.ExtensionID(id(74)), Provider: ir.PostgreSQL, Version: fulltextcontract.Version, Owner: ir.ObjectID(id(2)), Kind: fulltextcontract.IndexKind, Payload: payload})
	before, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	after := before
	after.Tables = append([]physical.PhysicalTable(nil), before.Tables...)
	for index := range after.Tables {
		if after.Tables[index].ID == ir.ModelID(id(2)) {
			after.Tables[index].Name = "posts_v2"
		}
	}
	after.Extensions = nil
	after = normalizePostgreSQLMigrationSchema(t, after)
	entry := reviewedPostgreSQLEntry(t, "002_rename_fulltext_drop", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	sql := plan.SQL()
	rename := `ALTER TABLE "reviewed"."posts" RENAME TO "posts_v2"`
	drop := `DROP TRIGGER "_golem_fulltext_` + id(74) + `_ai" ON "reviewed"."posts"`
	positions := []int{strings.Index(sql, rename), strings.Index(sql, drop)}
	if positions[1] < 0 || positions[0] <= positions[1] {
		t.Fatalf("renamed full-text drop order=%v:\n%s", positions, sql)
	}
	if strings.Contains(sql, `DROP TRIGGER "_golem_fulltext_`+id(74)+`_ai" ON "reviewed"."posts_v2"`) {
		t.Fatalf("full-text drop targeted the post-rename owner:\n%s", sql)
	}
}

func TestPlanIncrementalDropsFullTextTriggersBeforeIndexedColumn(t *testing.T) {
	provider := New()
	model := fixtureModel()
	payload, err := fulltextcontract.Encode(fulltextcontract.Index{Name: "content", Folding: fulltextcontract.FoldingNone, Fields: []fulltextcontract.Field{{ID: id(29), Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = append(model.Extensions, ir.ProviderExtensionIR{ID: ir.ExtensionID(id(74)), Provider: ir.PostgreSQL, Version: fulltextcontract.Version, Owner: ir.ObjectID(id(2)), Kind: fulltextcontract.IndexKind, Payload: payload})
	before, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	model.Extensions = nil
	fields := model.Models[1].Fields
	model.Models[1].Fields = append(append([]ir.FieldIR(nil), fields[:len(fields)-2]...), fields[len(fields)-1])
	after, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	entry := reviewedPostgreSQLEntry(t, "002_drop_fulltext_column", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	sql := plan.SQL()
	dropTrigger := strings.Index(sql, `DROP TRIGGER "_golem_fulltext_`+id(74)+`_ai"`)
	dropColumn := strings.Index(sql, `DROP COLUMN "title"`)
	if dropTrigger < 0 || dropColumn <= dropTrigger {
		t.Fatalf("full-text trigger was not dropped before its indexed column: trigger=%d column=%d:\n%s", dropTrigger, dropColumn, sql)
	}
}

func TestPlanIncrementalRebuildsChangedSemanticPgvectorStorageInOrder(t *testing.T) {
	provider := New()
	model := fixtureModel()
	extensionID := ir.ExtensionID(id(73))
	setSemantic := func(dimensions uint16) {
		t.Helper()
		payload, err := semanticcontract.Encode(semanticcontract.Index{Name: "related", Space: "content", Dimensions: dimensions, Fields: []string{id(29)}, Metric: "cosine"})
		if err != nil {
			t.Fatal(err)
		}
		model.Extensions = []ir.ProviderExtensionIR{{ID: extensionID, Provider: ir.PostgreSQL, Version: 1, Owner: ir.ObjectID(id(2)), Kind: semanticcontract.IndexKind, Payload: payload}}
	}
	setSemantic(3)
	before, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	setSemantic(4)
	after, err := provider.Lower(context.Background(), model, physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	entry := reviewedPostgreSQLEntry(t, "002_semantic_rewrite", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	sql := plan.SQL()
	base := "_golem_semantic_" + string(extensionID)
	drop := `DROP TABLE "reviewed"."` + base + `_vec"`
	create := `CREATE TABLE "reviewed"."` + base + `_vec"`
	dropPosition, createPosition := strings.Index(sql, drop), strings.Index(sql, create)
	if dropPosition < 0 || createPosition < 0 || dropPosition >= createPosition {
		t.Fatalf("semantic rewrite did not drop before recreate:\n%s", sql)
	}
	if !strings.Contains(sql[createPosition:], `vector(4)`) || strings.Contains(sql[createPosition:], `USING hnsw`) {
		t.Fatalf("semantic rewrite omitted new pgvector contract:\n%s", sql)
	}
}

func TestSystemOutboxV1IncrementalPlanPostgreSQL(t *testing.T) {
	provider := New()
	after, err := provider.Lower(context.Background(), fixtureModel(), physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	legacyAfter := after
	legacyAfter.System.Objects = nil
	for _, object := range after.System.Objects {
		if object.Kind != physical.SystemOutboxDelivery {
			legacyAfter.System.Objects = append(legacyAfter.System.Objects, object)
		}
	}
	legacyAfter = normalizePostgreSQLMigrationSchema(t, legacyAfter)
	before := legacyAfter
	before.System.Objects = nil
	for _, object := range legacyAfter.System.Objects {
		if object.Kind != physical.SystemOutbox {
			before.System.Objects = append(before.System.Objects, object)
		}
	}
	before = normalizePostgreSQLMigrationSchema(t, before)
	entry := reviewedPostgreSQLEntry(t, "002_outbox_v1", before, legacyAfter, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`CREATE TABLE "_golem"."_golem_outbox"`, `"before_identity" bytea`, `"delete_snapshot" bytea`, `UNIQUE ("causation_id", "transaction_ordinal")`, `CREATE INDEX "_golem_outbox_pending"`} {
		if !strings.Contains(plan.SQL(), fragment) {
			t.Fatalf("outbox migration missing %q:\n%s", fragment, plan.SQL())
		}
	}
}

func TestSystemUpsertGuardV1IncrementalPlanPostgreSQLHasNoRelationDDL(t *testing.T) {
	provider := New()
	after, err := provider.Lower(context.Background(), fixtureModel(), physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	before := after
	before.System.Objects = nil
	for _, object := range after.System.Objects {
		if object.Kind != physical.SystemUpsertGuard {
			before.System.Objects = append(before.System.Objects, object)
		}
	}
	before = normalizePostgreSQLMigrationSchema(t, before)
	entry := reviewedPostgreSQLEntry(t, "003_upsert_guard_v1", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.SQL(), `_golem_upsert_guard`) {
		t.Fatalf("PostgreSQL upsert guard rendered a relation:\n%s", plan.SQL())
	}
}

func TestDeliverySystemObjectUpgradePlanPostgreSQL(t *testing.T) {
	provider := New()
	after, err := provider.Lower(context.Background(), fixtureModel(), physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	before := after
	before.System.Objects = nil
	for _, object := range after.System.Objects {
		if object.Kind != physical.SystemOutboxDelivery {
			before.System.Objects = append(before.System.Objects, object)
		}
	}
	before = normalizePostgreSQLMigrationSchema(t, before)
	entry := reviewedPostgreSQLEntry(t, "004_p7_delivery", before, after, nil)
	plan, err := provider.PlanIncremental(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		`CREATE TABLE "_golem"."_golem_outbox_delivery"`,
		`"first_recorded_at" timestamptz(6) NOT NULL`,
		`"attempt_count" bigint NOT NULL`,
		`"status" IN ('pending','leased','delivered','blocked','retired')`,
		`CREATE INDEX "_golem_outbox_delivery_pending"`,
		`INSERT INTO "_golem"."_golem_outbox_delivery"`,
		`FROM "_golem"."_golem_outbox" GROUP BY "causation_id" ON CONFLICT ("causation_id") DO NOTHING`,
	} {
		if !strings.Contains(plan.SQL(), fragment) {
			t.Fatalf("delivery migration missing %q:\n%s", fragment, plan.SQL())
		}
	}
}

func TestPlanIncrementalRefusesUnregisteredCastAndRequiredAdd(t *testing.T) {
	provider := New()
	base, err := provider.Lower(context.Background(), fixtureModel(), physical.LowerOptions{Namespace: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("cast", func(t *testing.T) {
		after, normalizeErr := physical.Normalize(base)
		if normalizeErr != nil {
			t.Fatal(normalizeErr)
		}
		posts := postgresqlTablePointer(&after, ir.ModelID(id(2)))
		for index := range posts.Columns {
			if posts.Columns[index].ID == ir.FieldID(id(23)) {
				posts.Columns[index].Storage = physical.StorageType{Kind: physical.StoragePostgreSQLDouble}
			}
		}
		after = normalizePostgreSQLMigrationSchema(t, after)
		entry := reviewedPostgreSQLEntry(t, "cast", base, after, nil)
		if _, err := provider.PlanIncremental(entry); err == nil || !strings.Contains(err.Error(), "AlterColumnType") && !strings.Contains(err.Error(), "alterColumnType") {
			t.Fatalf("error=%v; want unregistered cast refusal", err)
		}
	})
	t.Run("required add", func(t *testing.T) {
		after, normalizeErr := physical.Normalize(base)
		if normalizeErr != nil {
			t.Fatal(normalizeErr)
		}
		posts := postgresqlTablePointer(&after, ir.ModelID(id(2)))
		posts.Columns = append(posts.Columns, physical.PhysicalColumn{ID: ir.FieldID(id(901)), Name: "required", Ordinal: uint32(len(posts.Columns)), Storage: physical.StorageType{Kind: physical.StoragePostgreSQLText}, Nullable: false, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}})
		after = normalizePostgreSQLMigrationSchema(t, after)
		entry := reviewedPostgreSQLEntry(t, "required", base, after, nil)
		if _, err := provider.PlanIncremental(entry); err == nil || !strings.Contains(err.Error(), "has no reviewed companion") {
			t.Fatalf("error=%v; want required-add refusal", err)
		}
	})
}

func TestIdentityTransitionDropsExistingDefaultFirst(t *testing.T) {
	table := physical.PhysicalTable{ID: ir.ModelID(id(910)), Name: "items"}
	literal := ir.TypedLiteralIR{Kind: ir.LiteralInteger, Canonical: "7"}
	before := physical.PhysicalColumn{ID: ir.FieldID(id(911)), Name: "id", Storage: physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}, Default: physical.PhysicalDefault{Kind: physical.DefaultLiteral, Literal: &literal}}
	identityStorage := physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}
	identity := physical.Expression{Kind: physical.ExpressionFunction, Type: identityStorage, Symbol: postgresSymbol("golem.postgresql.default.identity.v1", ir.SchemaSymbolFunction)}
	after := before
	after.Default = physical.PhysicalDefault{Kind: physical.DefaultProvider, Expression: &identity}
	renderer := ddlRenderer{schema: physical.PhysicalSchema{Namespace: physical.Namespace{Name: "reviewed"}}}
	statements, err := renderer.setColumnDefault(table, before, after)
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 2 || !strings.HasSuffix(statements[0], "DROP DEFAULT") || !strings.HasSuffix(statements[1], "ADD GENERATED BY DEFAULT AS IDENTITY") {
		t.Fatalf("identity transition statements=%#v", statements)
	}
}

func TestPostgreSQLMigrationArtifactMustEqualTypedRendering(t *testing.T) {
	entry := migration.ManifestEntry{ID: "002", Files: []migration.FileChecksum{{Path: "postgresql/002.sql"}, {Path: "postgresql/002.before.snapshot.json"}, {Path: "postgresql/002.after.snapshot.json"}}}
	files := map[string][]byte{"postgresql/002.sql": []byte("SELECT typed;\n")}
	if err := verifyPostgreSQLMigrationArtifact(entry, files, "SELECT typed;\n"); err != nil {
		t.Fatal(err)
	}
	files["postgresql/002.sql"] = []byte("SELECT decorative;\n")
	if err := verifyPostgreSQLMigrationArtifact(entry, files, "SELECT typed;\n"); err == nil {
		t.Fatal("decorative/tampered SQL artifact was accepted")
	}
	entry.Files = append(entry.Files, migration.FileChecksum{Path: "postgresql/duplicate.sql"})
	if err := verifyPostgreSQLMigrationArtifact(entry, files, "SELECT typed;\n"); err == nil {
		t.Fatal("multiple SQL artifacts were accepted")
	}
}

func TestPostgreSQLLedgerJSONRoundTripAndUnknownFieldRefusal(t *testing.T) {
	record := migration.LedgerEntry{MigrationID: "001", Files: []migration.FileChecksum{{Path: "postgresql/001.sql", SHA256: migration.Checksum([]byte("sql"))}}, Phases: []migration.LedgerPhase{{Ordinal: 0, Status: migration.PhaseApplied, AfterFingerprint: migration.Checksum([]byte("after"))}}}
	files, phases, err := encodePostgreSQLLedger(record)
	if err != nil {
		t.Fatal(err)
	}
	row := postgresqlLedgerRow{migrationID: "001", fileChecksums: files, phases: phases}
	decoded, err := decodePostgreSQLLedgerRow(row)
	if err != nil || len(decoded.Files) != 1 || len(decoded.Phases) != 1 {
		t.Fatalf("decoded=%#v error=%v", decoded, err)
	}
	row.fileChecksums = []byte(`[{"path":"postgresql/001.sql","sha256":"` + record.Files[0].SHA256 + `","extra":true}]`)
	if _, err := decodePostgreSQLLedgerRow(row); err == nil {
		t.Fatal("unknown ledger JSON field was accepted")
	}
}

func postgresqlMigrationBefore(t *testing.T, schema physical.PhysicalSchema) physical.PhysicalSchema {
	t.Helper()
	posts := postgresqlTablePointer(&schema, ir.ModelID(id(2)))
	day, ok := postgresqlColumn(*posts, ir.FieldID(id(24)))
	if !ok {
		t.Fatal("day field missing")
	}
	date := ir.TypedLiteralIR{Kind: ir.LiteralDate, Canonical: "2026-08-05"}
	for index := range posts.Columns {
		if posts.Columns[index].ID == day.ID {
			posts.Columns[index].Default = physical.PhysicalDefault{Kind: physical.DefaultLiteral, Literal: &date}
		}
	}
	extra := posts.Indexes[0]
	extra.ID = ir.IndexID(id(150))
	extra.Name = "idx_posts_old"
	posts.Indexes = append(posts.Indexes, extra)
	schema.Tables = append(schema.Tables, simplePostgreSQLTable(ir.ModelID(id(800)), ir.FieldID(id(801)), ir.KeyID(id(802)), "obsolete"))
	return normalizePostgreSQLMigrationSchema(t, schema)
}

func postgresqlMigrationAfter(t *testing.T, before physical.PhysicalSchema) physical.PhysicalSchema {
	t.Helper()
	after, err := physical.Normalize(before)
	if err != nil {
		t.Fatal(err)
	}
	filtered := after.Tables[:0]
	for _, table := range after.Tables {
		if table.ID != ir.ModelID(id(800)) {
			filtered = append(filtered, table)
		}
	}
	after.Tables = filtered
	posts := postgresqlTablePointer(&after, ir.ModelID(id(2)))
	posts.Name = "posts_v2"
	var columns []physical.PhysicalColumn
	for _, column := range posts.Columns {
		if column.ID == ir.FieldID(id(27)) {
			continue
		}
		if column.ID == ir.FieldID(id(29)) {
			column.Name = "headline"
		}
		if column.ID == ir.FieldID(id(23)) {
			value := ir.TypedLiteralIR{Kind: ir.LiteralDecimal, Canonical: "1.0000"}
			column.Nullable = true
			column.Default = physical.PhysicalDefault{Kind: physical.DefaultLiteral, Literal: &value}
		}
		if column.ID == ir.FieldID(id(24)) {
			column.Default = physical.PhysicalDefault{Kind: physical.DefaultNone}
		}
		column.Ordinal = uint32(len(columns))
		columns = append(columns, column)
	}
	columns = append(columns, physical.PhysicalColumn{ID: ir.FieldID(id(160)), Name: "note", Ordinal: uint32(len(columns)), Storage: physical.StorageType{Kind: physical.StoragePostgreSQLText}, Nullable: true, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}})
	posts.Columns = columns
	posts.Uniques = append(posts.Uniques, physical.PhysicalKey{ID: ir.KeyID(id(161)), Name: "uq_posts_headline", Columns: []ir.FieldID{ir.FieldID(id(29))}})
	posts.ForeignKeys[0].OnDelete = ir.ActionRestrict
	var plainCheck *physical.PhysicalCheck
	for index := range posts.Checks {
		if len(posts.Checks[index].RequiredCapabilities) == 0 {
			copy := posts.Checks[index]
			plainCheck = &copy
			posts.Checks = append(posts.Checks[:index], posts.Checks[index+1:]...)
			break
		}
	}
	if plainCheck == nil {
		t.Fatal("fixture has no portable check")
	}
	plainCheck.ID = ir.CheckID(id(162))
	plainCheck.Name = "ck_posts_reviewed"
	posts.Checks = append(posts.Checks, *plainCheck)
	var indexes []physical.PhysicalIndex
	for _, index := range posts.Indexes {
		if index.ID == ir.IndexID(id(150)) {
			continue
		}
		if index.ID == ir.IndexID(id(50)) {
			index.Name = "idx_posts_created_v2"
			indexes = append(indexes, index)
			created := index
			created.ID = ir.IndexID(id(163))
			created.Name = "idx_posts_headline"
			field := ir.FieldID(id(29))
			created.Keys = []physical.IndexKey{{Column: &field, Direction: ir.SortAsc, Nulls: ir.NullsDefault}}
			indexes = append(indexes, created)
		}
	}
	posts.Indexes = indexes
	after.Tables = append(after.Tables, simplePostgreSQLTable(ir.ModelID(id(820)), ir.FieldID(id(821)), ir.KeyID(id(822)), "audit_log"))
	return normalizePostgreSQLMigrationSchema(t, after)
}

func simplePostgreSQLTable(tableID ir.ModelID, fieldID ir.FieldID, keyID ir.KeyID, name physical.PhysicalName) physical.PhysicalTable {
	return physical.PhysicalTable{ID: tableID, Name: name, Columns: []physical.PhysicalColumn{{ID: fieldID, Name: "id", Ordinal: 0, Storage: physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}, Nullable: false, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}}}, PrimaryKey: &physical.PhysicalKey{ID: keyID, Name: physical.PhysicalName("pk_" + string(name)), Columns: []ir.FieldID{fieldID}}}
}

func postgresqlTablePointer(schema *physical.PhysicalSchema, id ir.ModelID) *physical.PhysicalTable {
	for index := range schema.Tables {
		if schema.Tables[index].ID == id {
			return &schema.Tables[index]
		}
	}
	panic("table missing: " + string(id))
}

func normalizePostgreSQLMigrationSchema(t *testing.T, schema physical.PhysicalSchema) physical.PhysicalSchema {
	t.Helper()
	normalized, err := physical.Normalize(schema)
	if err != nil {
		t.Fatal(err)
	}
	return normalized
}

func reviewedPostgreSQLEntry(t *testing.T, migrationID migration.MigrationID, before, after physical.PhysicalSchema, parent *migration.ManifestEntry) migration.ManifestEntry {
	t.Helper()
	plan, err := migration.Diff(before, after)
	if err != nil {
		t.Fatal(err)
	}
	beforeFingerprint, _ := physical.PhysicalFingerprint(before)
	afterFingerprint, _ := physical.PhysicalFingerprint(after)
	allowlistFingerprint, _ := physical.UnmanagedAllowlistFingerprint(after)
	entry := migration.ManifestEntry{ID: migrationID, Operations: plan.Operations, Phases: plan.Phases, BeforeModel: migration.Checksum([]byte("model:" + beforeFingerprint.String())), AfterModel: migration.Checksum([]byte("model:" + afterFingerprint.String())), BeforePhysical: migration.Digest(beforeFingerprint.String()), AfterPhysical: migration.Digest(afterFingerprint.String()), BeforeSnapshot: before, AfterSnapshot: after, UnmanagedAllowlistDigest: migration.Digest(allowlistFingerprint.String())}
	if parent != nil {
		entry.ParentID = parent.ID
		entry.ParentChainHash = parent.ChainHash
		entry.BeforeModel = parent.AfterModel
	}
	for _, operation := range plan.Operations {
		entry.Risks = append(entry.Risks, migration.OperationRisk{OperationID: operation.ID, Risk: operation.Risk})
		if migration.RequiresApproval(operation) {
			entry.Approvals = append(entry.Approvals, migration.Approval{OperationID: operation.ID, Risk: operation.Risk, Before: operation.Before, After: operation.After})
		}
	}
	return entry
}

func TestLiveReviewedPostgreSQLMigration(t *testing.T) {
	dsn := testenv.DisposablePostgreSQL(t, testenv.PostgreSQLDSNVariable)
	provider := New()
	database, _, err := provider.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cleanup := func(namespace string) {
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "` + namespace + `" CASCADE`)
		_, _ = database.Exec(`DROP SCHEMA IF EXISTS "_golem" CASCADE`)
	}

	t.Run("incremental rollback and tampered ledger", func(t *testing.T) {
		const namespace = "golem_p1_migrate_live"
		cleanup(namespace)
		defer cleanup(namespace)
		empty := canonicalEmptyPostgreSQLMigrationSchema(t, namespace)
		initial := livePostgreSQLMigrationSchema(t, namespace, false, false)
		first := reviewedPostgreSQLEntry(t, "001_initial", empty, initial, nil)
		first, firstFiles := finalizePostgreSQLEntry(t, provider, first)
		secondSchema := livePostgreSQLMigrationSchema(t, namespace, true, true)
		second := reviewedPostgreSQLEntry(t, "002_incremental", initial, secondSchema, &first)
		second, secondFiles := finalizePostgreSQLEntry(t, provider, second)
		files := mergePostgreSQLMigrationFiles(firstFiles, secondFiles)
		manifest := reviewedPostgreSQLManifest(provider, first, second)
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatalf("bootstrap: %v", err)
		}
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatalf("incremental: %v", err)
		}
		ledger, err := provider.ReadLedger(context.Background(), database)
		if err != nil || len(ledger) != 2 {
			t.Fatalf("ledger=%#v error=%v", ledger, err)
		}
		if err := migration.VerifyLedger(manifest, ledger); err != nil {
			t.Fatal(err)
		}
		var identity string
		if err := database.Get(&identity, `SELECT a.attidentity::text FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid=a.attrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname='items' AND a.attname='id'`, namespace); err != nil || identity != "d" {
			t.Fatalf("identity=%q error=%v", identity, err)
		}
		if _, err := database.Exec(`INSERT INTO "` + namespace + `"."items" ("name") VALUES ('duplicate'),('duplicate')`); err != nil {
			t.Fatal(err)
		}
		uniqueSchema, normalizeErr := physical.Normalize(secondSchema)
		if normalizeErr != nil {
			t.Fatal(normalizeErr)
		}
		items := postgresqlTablePointer(&uniqueSchema, ir.ModelID(id(950)))
		items.Uniques = append(items.Uniques, physical.PhysicalKey{ID: ir.KeyID(id(954)), Name: "uq_items_name", Columns: []ir.FieldID{ir.FieldID(id(952))}})
		uniqueSchema = normalizePostgreSQLMigrationSchema(t, uniqueSchema)
		third := reviewedPostgreSQLEntry(t, "003_unique", secondSchema, uniqueSchema, &second)
		third, thirdFiles := finalizePostgreSQLEntry(t, provider, third)
		failedManifest := reviewedPostgreSQLManifest(provider, first, second, third)
		failedFiles := mergePostgreSQLMigrationFiles(files, thirdFiles)
		if err := provider.ApplyMigration(context.Background(), database, failedManifest, failedFiles); err == nil {
			t.Fatal("duplicate-data unique migration unexpectedly succeeded")
		}
		ledger, err = provider.ReadLedger(context.Background(), database)
		if err != nil || len(ledger) != 2 {
			t.Fatalf("failed migration advanced ledger=%#v error=%v", ledger, err)
		}
		if err := provider.Verify(context.Background(), database, secondSchema); err != nil {
			t.Fatalf("failed migration did not roll back schema: %v", err)
		}
		if _, err := database.Exec(`UPDATE "_golem"."_golem_migrations" SET parent_chain_hash='tampered' WHERE migration_id='001_initial'`); err != nil {
			t.Fatal(err)
		}
		if err := provider.ApplyMigration(context.Background(), database, failedManifest, failedFiles); err == nil {
			t.Fatal("tampered ledger was accepted")
		}
	})

	t.Run("concurrent next entry applies once", func(t *testing.T) {
		const namespace = "golem_p1_migrate_concurrent"
		cleanup(namespace)
		defer cleanup(namespace)
		empty := canonicalEmptyPostgreSQLMigrationSchema(t, namespace)
		initial := livePostgreSQLMigrationSchema(t, namespace, false, false)
		first := reviewedPostgreSQLEntry(t, "001_initial", empty, initial, nil)
		first, firstFiles := finalizePostgreSQLEntry(t, provider, first)
		secondSchema := livePostgreSQLMigrationSchema(t, namespace, true, true)
		second := reviewedPostgreSQLEntry(t, "002_incremental", initial, secondSchema, &first)
		second, secondFiles := finalizePostgreSQLEntry(t, provider, second)
		manifest := reviewedPostgreSQLManifest(provider, first, second)
		files := mergePostgreSQLMigrationFiles(firstFiles, secondFiles)
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatalf("bootstrap: %v", err)
		}
		start := make(chan struct{})
		errors := make(chan error, 2)
		var wait sync.WaitGroup
		for runner := 0; runner < 2; runner++ {
			wait.Add(1)
			go func() {
				defer wait.Done()
				<-start
				errors <- provider.ApplyMigration(context.Background(), database, manifest, files)
			}()
		}
		close(start)
		wait.Wait()
		close(errors)
		successes := 0
		for applyErr := range errors {
			if applyErr == nil {
				successes++
			} else if !strings.Contains(applyErr.Error(), "no unapplied reviewed entry") {
				t.Fatalf("unexpected concurrent result: %v", applyErr)
			}
		}
		if successes != 1 {
			t.Fatalf("successful concurrent runners=%d want=1", successes)
		}
		ledger, err := provider.ReadLedger(context.Background(), database)
		if err != nil || len(ledger) != 2 {
			t.Fatalf("ledger=%#v error=%v", ledger, err)
		}
	})

	t.Run("full-text index backfills existing rows", func(t *testing.T) {
		const namespace = "golem_fulltext_migrate_live"
		cleanup(namespace)
		defer cleanup(namespace)
		empty := canonicalEmptyPostgreSQLMigrationSchema(t, namespace)
		initial := livePostgreSQLMigrationSchema(t, namespace, false, false)
		first := reviewedPostgreSQLEntry(t, "001_initial", empty, initial, nil)
		first, firstFiles := finalizePostgreSQLEntry(t, provider, first)
		if err := provider.ApplyMigration(context.Background(), database, reviewedPostgreSQLManifest(provider, first), firstFiles); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`INSERT INTO "golem_fulltext_migrate_live"."items" ("id","name") VALUES (1,'Renée mailbox')`); err != nil {
			t.Fatal(err)
		}
		payload, err := fulltextcontract.Encode(fulltextcontract.Index{Name: "content", Folding: fulltextcontract.FoldingDiacritics, Fields: []fulltextcontract.Field{{ID: id(952), Weight: 1}}})
		if err != nil {
			t.Fatal(err)
		}
		extensionID := ir.ExtensionID(id(956))
		extension, err := fulltextstorage.Lower(ir.ProviderExtensionIR{ID: extensionID, Provider: ir.PostgreSQL, Version: fulltextcontract.Version, Owner: ir.ObjectID(id(950)), Kind: fulltextcontract.IndexKind, Payload: payload}, *postgresqlTablePointer(&initial, ir.ModelID(id(950))))
		if err != nil {
			t.Fatal(err)
		}
		after := initial
		after.Extensions = []physical.Extension{extension}
		after = normalizePostgreSQLMigrationSchema(t, after)
		second := reviewedPostgreSQLEntry(t, "002_fulltext", initial, after, &first)
		second, secondFiles := finalizePostgreSQLEntry(t, provider, second)
		manifest := reviewedPostgreSQLManifest(provider, first, second)
		files := mergePostgreSQLMigrationFiles(firstFiles, secondFiles)
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatal(err)
		}
		if err := provider.Verify(context.Background(), database, after); err != nil {
			t.Fatal(err)
		}
		var count int
		base := "_golem_fulltext_" + string(extensionID)
		if err := database.Get(&count, `SELECT count(*) FROM "golem_fulltext_migrate_live"."`+base+`_fts" WHERE "document" @@ to_tsquery('simple','renee')`); err != nil || count != 1 {
			t.Fatalf("backfilled full-text rows=%d err=%v", count, err)
		}
		renamed := after
		renamed.Tables = append([]physical.PhysicalTable(nil), after.Tables...)
		for tableIndex := range renamed.Tables {
			renamed.Tables[tableIndex].Columns = append([]physical.PhysicalColumn(nil), renamed.Tables[tableIndex].Columns...)
			for columnIndex := range renamed.Tables[tableIndex].Columns {
				if renamed.Tables[tableIndex].Columns[columnIndex].ID == ir.FieldID(id(952)) {
					renamed.Tables[tableIndex].Columns[columnIndex].Name = "content"
				}
			}
		}
		renamed = normalizePostgreSQLMigrationSchema(t, renamed)
		third := reviewedPostgreSQLEntry(t, "003_rename_indexed_column", after, renamed, &second)
		third, thirdFiles := finalizePostgreSQLEntry(t, provider, third)
		manifest = reviewedPostgreSQLManifest(provider, first, second, third)
		files = mergePostgreSQLMigrationFiles(firstFiles, secondFiles, thirdFiles)
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`UPDATE "golem_fulltext_migrate_live"."items" SET "content"='renamed mailbox' WHERE "id"=1`); err != nil {
			t.Fatal(err)
		}
		if err := database.Get(&count, `SELECT count(*) FROM "golem_fulltext_migrate_live"."`+base+`_fts" WHERE "document" @@ to_tsquery('simple','renamed')`); err != nil || count != 1 {
			t.Fatalf("full-text rows after indexed-column rename=%d err=%v", count, err)
		}
		if err := provider.Verify(context.Background(), database, renamed); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("P6 to P7 delivery upgrade preserves and backfills facts", func(t *testing.T) {
		const namespace = "golem_p7_delivery_upgrade"
		cleanup(namespace)
		defer cleanup(namespace)
		empty := canonicalEmptyPostgreSQLMigrationSchema(t, namespace)
		p7 := livePostgreSQLMigrationSchema(t, namespace, false, false)
		p6 := p7
		p6.System.Objects = nil
		for _, object := range p7.System.Objects {
			if object.Kind != physical.SystemOutboxDelivery {
				p6.System.Objects = append(p6.System.Objects, object)
			}
		}
		p6 = normalizePostgreSQLMigrationSchema(t, p6)
		first := reviewedPostgreSQLEntry(t, "001_p6", empty, p6, nil)
		first, firstFiles := finalizePostgreSQLEntry(t, provider, first)
		second := reviewedPostgreSQLEntry(t, "002_p7_delivery", p6, p7, &first)
		second, secondFiles := finalizePostgreSQLEntry(t, provider, second)
		manifest := reviewedPostgreSQLManifest(provider, first, second)
		files := mergePostgreSQLMigrationFiles(firstFiles, secondFiles)
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatalf("P6 bootstrap: %v", err)
		}
		const causation = "00000000-0000-4000-8000-000000000001"
		for ordinal, recorded := range []string{"2026-08-07T10:00:02Z", "2026-08-07T10:00:01Z"} {
			_, err := database.Exec(`INSERT INTO "_golem"."_golem_outbox" ("event_id","fact_version","codec_identity","generation_fingerprint","model_id","action","after_identity","causation_id","transaction_ordinal","metadata","recorded_at") VALUES ($1,1,'golem.fact.v1','fingerprint','model','created',$2,$3,$4,$5,$6::timestamptz)`,
				fmt.Sprintf("00000000-0000-4000-8000-%012d", ordinal+1), []byte{1}, causation, ordinal+1, []byte{byte(ordinal + 1)}, recorded)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := provider.ApplyMigration(context.Background(), database, manifest, files); err != nil {
			t.Fatalf("P7 delivery upgrade: %v", err)
		}
		if err := provider.Verify(context.Background(), database, p7); err != nil {
			t.Fatal(err)
		}
		var status string
		var facts, deliveries int
		if err := database.Get(&facts, `SELECT count(*) FROM "_golem"."_golem_outbox"`); err != nil || facts != 2 {
			t.Fatalf("facts=%d error=%v", facts, err)
		}
		if err := database.Get(&deliveries, `SELECT count(*) FROM "_golem"."_golem_outbox_delivery"`); err != nil || deliveries != 1 {
			t.Fatalf("deliveries=%d error=%v", deliveries, err)
		}
		if err := database.Get(&status, `SELECT "status" FROM "_golem"."_golem_outbox_delivery" WHERE "causation_id"=$1`, causation); err != nil || status != "pending" {
			t.Fatalf("status=%q error=%v", status, err)
		}
	})
}

func canonicalEmptyPostgreSQLMigrationSchema(t *testing.T, namespace physical.PhysicalName) physical.PhysicalSchema {
	t.Helper()
	return normalizePostgreSQLMigrationSchema(t, physical.PhysicalSchema{Version: physical.SchemaFormatVersion, CanonicalVersion: physical.CanonicalFormatVersion, Provider: New().Manifest(), Namespace: physical.Namespace{Name: namespace}})
}

func livePostgreSQLMigrationSchema(t *testing.T, namespace physical.PhysicalName, note, identity bool) physical.PhysicalSchema {
	t.Helper()
	idStorage := physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}
	defaultValue := ir.TypedLiteralIR{Kind: ir.LiteralInteger, Canonical: "7"}
	idDefault := physical.PhysicalDefault{Kind: physical.DefaultLiteral, Literal: &defaultValue}
	if identity {
		expression := physical.Expression{Kind: physical.ExpressionFunction, Type: idStorage, Symbol: postgresSymbol("golem.postgresql.default.identity.v1", ir.SchemaSymbolFunction)}
		idDefault = physical.PhysicalDefault{Kind: physical.DefaultProvider, Expression: &expression}
	}
	table := physical.PhysicalTable{ID: ir.ModelID(id(950)), Name: "items", Columns: []physical.PhysicalColumn{
		{ID: ir.FieldID(id(951)), Name: "id", Ordinal: 0, Storage: idStorage, Nullable: false, Default: idDefault},
		{ID: ir.FieldID(id(952)), Name: "name", Ordinal: 1, Storage: physical.StorageType{Kind: physical.StoragePostgreSQLText}, Nullable: true, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}},
	}, PrimaryKey: &physical.PhysicalKey{ID: ir.KeyID(id(953)), Name: "pk_items", Columns: []ir.FieldID{ir.FieldID(id(951))}}}
	if note {
		table.Columns = append(table.Columns, physical.PhysicalColumn{ID: ir.FieldID(id(955)), Name: "note", Ordinal: 2, Storage: physical.StorageType{Kind: physical.StoragePostgreSQLText}, Nullable: true, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}})
	}
	return normalizePostgreSQLMigrationSchema(t, physical.PhysicalSchema{Version: physical.SchemaFormatVersion, CanonicalVersion: physical.CanonicalFormatVersion, Provider: New().Manifest(), Namespace: physical.Namespace{Name: namespace}, System: systemSchema(), Tables: []physical.PhysicalTable{table}})
}

func finalizePostgreSQLEntry(t *testing.T, provider *Provider, entry migration.ManifestEntry) (migration.ManifestEntry, map[string][]byte) {
	t.Helper()
	plan, err := migration.Diff(entry.BeforeSnapshot, entry.AfterSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	var sqlBytes []byte
	if plan.Initial {
		script, renderErr := provider.RenderInitial(entry.AfterSnapshot)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		sqlBytes = []byte(script.SQL())
	} else {
		rendered, renderErr := provider.PlanIncremental(entry)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		sqlBytes = []byte(rendered.SQL())
	}
	beforeBytes, err := json.Marshal(entry.BeforeSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	afterBytes, err := json.Marshal(entry.AfterSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	base := "migrations/postgresql/" + string(entry.ID)
	files := map[string][]byte{base + ".sql": sqlBytes, base + ".before.snapshot.json": beforeBytes, base + ".after.snapshot.json": afterBytes}
	entry.Files = []migration.FileChecksum{{Path: base + ".sql", SHA256: migration.Checksum(sqlBytes)}, {Path: base + ".before.snapshot.json", SHA256: migration.Checksum(beforeBytes)}, {Path: base + ".after.snapshot.json", SHA256: migration.Checksum(afterBytes)}}
	entry.ChainHash = migration.ChainHash(entry)
	return entry, files
}

func reviewedPostgreSQLManifest(provider *Provider, entries ...migration.ManifestEntry) migration.Manifest {
	manifestProvider := provider.Manifest()
	if len(entries) != 0 {
		manifestProvider = entries[0].BeforeSnapshot.Provider
	}
	return migration.Manifest{FormatVersion: migration.ManifestFormatVersion, CanonicalVersion: migration.ManifestCanonicalVersion, HashAlgorithm: "sha256", GeneratorVersion: "postgresql-live-test-v1", Provider: manifestProvider, Entries: entries}
}

func mergePostgreSQLMigrationFiles(groups ...map[string][]byte) map[string][]byte {
	result := map[string][]byte{}
	for _, group := range groups {
		for path, content := range group {
			result[path] = content
		}
	}
	return result
}
