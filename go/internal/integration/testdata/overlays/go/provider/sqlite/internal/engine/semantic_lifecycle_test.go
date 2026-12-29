package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	"github.com/jmoiron/sqlx"
	sqlite3 "github.com/ncruces/go-sqlite3"
)

type lifecycleEmbedder struct {
	specification embedding.Specification
	onEmbed       func()
}

type lifecycleIdentity struct{ id int64 }

func (row *lifecycleIdentity) Destinations() []any { return []any{&row.id} }
func (row *lifecycleIdentity) RawValues() []any    { return []any{row.id} }

func (provider lifecycleEmbedder) Specification() embedding.Specification {
	return provider.specification
}

func (provider lifecycleEmbedder) Embed(_ context.Context, inputs []embedding.Input) ([]embedding.Vector, error) {
	if provider.onEmbed != nil {
		provider.onEmbed()
	}
	vector, err := embedding.NewVector([]float32{1, 0, 0})
	if err != nil {
		return nil, err
	}
	result := make([]embedding.Vector, len(inputs))
	for index := range result {
		result[index] = vector
	}
	return result, nil
}

func TestSQLiteReviewedSemanticReplacementFencesUnobservedPassAndAllowsDisable(t *testing.T) {
	ctx := context.Background()
	provider := New()
	base := incrementalFixtureSchema(t, true)
	for index := range base.Tables {
		if base.Tables[index].ID != fixtureItemTable {
			continue
		}
		for position := range base.Tables[index].Columns {
			if base.Tables[index].Columns[position].ID == fixtureItemNoteField {
				base.Tables[index].Columns[position].Storage = physical.StorageType{Kind: physical.StorageSQLiteText}
			}
		}
	}
	base = normalizeMigrationFixture(t, base)
	const extensionID ir.ExtensionID = "70000000000000000000000000000001"
	indexSchema := func(field ir.FieldID) physical.PhysicalSchema {
		t.Helper()
		payload, err := semanticcontract.Encode(semanticcontract.Index{Name: "related", Space: "content", Dimensions: 3, Fields: []string{string(field)}, Metric: "cosine"})
		if err != nil {
			t.Fatal(err)
		}
		extension, err := semanticstorage.Lower(ir.ProviderExtensionIR{ID: extensionID, Provider: ir.SQLite, Version: semanticcontract.Version, Owner: ir.ObjectID(fixtureItemTable), Kind: semanticcontract.IndexKind, Payload: payload}, migrationFixtureTable(t, base, fixtureItemTable))
		if err != nil {
			t.Fatal(err)
		}
		schema := base
		schema.Extensions = []physical.Extension{extension}
		return normalizeMigrationFixture(t, schema)
	}
	before, after := indexSchema(fixtureItemNameField), indexSchema(fixtureItemNoteField)
	history, files := chainMigrationFixtures(t, canonicalEmptyMigrationSchema(t, before), before, after, base)
	database := openBlankFixture(t, provider, "semantic-lifecycle.db")
	if err := provider.ApplyMigration(ctx, database, history, files); err != nil {
		t.Fatalf("apply reviewed initial migration: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO items(id,name,note) VALUES(1,'old source','replacement source')`); err != nil {
		t.Fatal(err)
	}
	specification, err := embedding.NewSpecification("test", "model", "v1", 3, 8)
	if err != nil {
		t.Fatal(err)
	}
	managerFor := func(database *sqlx.DB, schema physical.PhysicalSchema, head string, onEmbed func()) *semanticruntime.Manager {
		t.Helper()
		registry, err := embedding.NewRegistry(map[string]embedding.Provider{"content": lifecycleEmbedder{specification: specification, onEmbed: onEmbed}})
		if err != nil {
			t.Fatal(err)
		}
		inventory, err := semanticruntime.NewInventory(schema, registry)
		if err != nil {
			t.Fatal(err)
		}
		manager, err := semanticruntime.NewReviewedSQLiteManager(database, schema, inventory, head, nil)
		if err != nil {
			t.Fatal(err)
		}
		return manager
	}
	replaced := false
	old := managerFor(database, before, string(history.Entries[0].ChainHash), func() {
		if replaced {
			return
		}
		if err := provider.ApplyMigration(ctx, database, history, files); err != nil {
			t.Fatalf("apply reviewed replacement: %v", err)
		}
		if err := provider.Verify(ctx, database, after); err != nil {
			t.Fatalf("verify replacement: %v", err)
		}
		replaced = true
	})
	oldErr := old.Refresh(ctx, fixtureItemTable, "related")
	if !replaced {
		t.Fatalf("old pass did not reach replacement boundary: %v", oldErr)
	}
	descriptor, err := semanticstorage.Decode(after.Extensions[0])
	if err != nil {
		t.Fatal(err)
	}
	vectorsTable := physical.QuoteIdentifier(physical.PhysicalName(string(descriptor.Storage) + "_vec"))
	var vectors int
	if err := database.GetContext(ctx, &vectors, "SELECT count(*) FROM "+vectorsTable); err != nil {
		t.Fatal(err)
	}
	if vectors != 0 {
		t.Errorf("unobserved old pass wrote %d vectors into replacement storage", vectors)
	}
	replacement := managerFor(database, after, string(history.Entries[1].ChainHash), nil)
	if err := replacement.Refresh(ctx, fixtureItemTable, "related"); err != nil {
		t.Fatalf("backfill replacement: %v", err)
	}
	if err := database.GetContext(ctx, &vectors, "SELECT count(*) FROM "+vectorsTable); err != nil || vectors != 1 {
		t.Fatalf("replacement backfill: vectors=%d error=%v", vectors, err)
	}
	candidates := semanticruntime.Candidates{
		SQL: "SELECT id FROM items", Columns: []string{"id"},
		MaxStatementParameters: 100, MaxStatementBytes: 12000, MaxStatementAliases: 20,
		NewScan: func() semanticruntime.IdentityScan { return &lifecycleIdentity{} },
	}
	oldRanks, err := old.Query(ctx, fixtureItemTable, "related", "sample", candidates, 1)
	if !errors.Is(err, semanticruntime.ErrStaleGeneration) || len(oldRanks) != 0 {
		t.Errorf("stale definition observed replacement vectors: results=%v error=%v", oldRanks, err)
	}
	newRanks, err := replacement.Query(ctx, fixtureItemTable, "related", "sample", candidates, 1)
	if err != nil || len(newRanks) != 1 {
		t.Fatalf("current definition did not observe its vectors: results=%v error=%v", newRanks, err)
	}
	noCandidates := candidates
	noCandidates.SQL = "SELECT id FROM items WHERE 1=0"
	if ranks, err := replacement.Query(ctx, fixtureItemTable, "related", "sample", noCandidates, 1); err != nil || len(ranks) != 0 {
		t.Errorf("current generation with no candidates: results=%v error=%v", ranks, err)
	}
	if _, err := old.QueryByKey(ctx, fixtureItemTable, "related", newRanks[0].Key, candidates, candidates, 1); !errors.Is(err, semanticruntime.ErrStaleGeneration) {
		t.Errorf("old source vector query returned %v", err)
	}
	transaction, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.Rollback()
	if err := old.MarkStale(ctx, transaction, fixtureItemTable, 100, []semanticruntime.MarkRecord{{Identity: []any{int64(1)}}}); !errors.Is(err, semanticruntime.ErrStaleGeneration) {
		t.Errorf("old ambient transaction mark returned %v", err)
	}
	if err := transaction.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ name, statement string }{
		{"missing head", `DELETE FROM _golem_migrations`},
		{"multiple heads", `INSERT INTO _golem_migrations
			(migration_id,parent_chain_hash,chain_hash,file_checksums,before_physical_fingerprint,after_physical_fingerprint,phases,applied_at)
			SELECT 'fixture-fork',parent_chain_hash,lower(hex(zeroblob(32))),file_checksums,before_physical_fingerprint,after_physical_fingerprint,phases,applied_at
			FROM _golem_migrations WHERE chain_hash=?`},
	} {
		t.Run(change.name, func(t *testing.T) {
			tx, err := database.BeginTxx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			var args []any
			if change.name == "multiple heads" {
				args = append(args, string(history.Entries[1].ChainHash))
			}
			if _, err := tx.ExecContext(ctx, change.statement, args...); err != nil {
				t.Fatal(err)
			}
			records := []semanticruntime.MarkRecord{{Key: newRanks[0].Key, Identity: []any{int64(1)}}}
			if err := replacement.MarkStale(ctx, tx, fixtureItemTable, 100, records); !errors.Is(err, semanticruntime.ErrStaleGeneration) {
				t.Errorf("generation check with %s returned %v", change.name, err)
			}
		})
	}
	sameProjectionOldHead := managerFor(database, after, string(history.Entries[0].ChainHash), nil)
	if sameProjectionOldHead.IndexRefs()[0].Projection == replacement.IndexRefs()[0].Projection {
		t.Error("identical projections with different ledger heads qualified the same job")
	}

	var path string
	if err := database.GetContext(ctx, &path, `SELECT file FROM pragma_database_list WHERE name='main'`); err != nil {
		t.Fatal(err)
	}
	write, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer write.Rollback()
	records := []semanticruntime.MarkRecord{{Key: newRanks[0].Key, Identity: []any{int64(1)}}}
	if err := replacement.MarkStale(ctx, write, fixtureItemTable, 100, records); err != nil {
		t.Fatal(err)
	}
	if err := write.Commit(); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := provider.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	manager := managerFor(reopened, after, string(history.Entries[1].ChainHash), nil)
	pending, err := manager.RecoverPending(ctx)
	if err != nil || len(pending) != 1 || pending[0] != replacement.IndexRefs()[0] {
		t.Fatalf("reopened pending index: refs=%v error=%v", pending, err)
	}
	if more, err := manager.Drain(ctx, fixtureItemTable, "related"); err != nil || more {
		t.Fatalf("reopened incremental drain: pending=%v error=%v", more, err)
	}

	if err := provider.ApplyMigration(ctx, database, history, files); err != nil {
		t.Fatalf("apply reviewed retirement: %v", err)
	}
	if err := provider.Verify(ctx, database, base); err != nil {
		t.Fatalf("verify disabled index: %v", err)
	}
	var kept int
	if err := database.GetContext(ctx, &kept, `SELECT count(*) FROM items WHERE id=1 AND name='old source' AND note='replacement source'`); err != nil || kept != 1 {
		t.Fatalf("retirement did not preserve source: rows=%d, error=%v", kept, err)
	}
}

func TestSQLiteReviewedSemanticWriteTransactionStartsImmediate(t *testing.T) {
	ctx := context.Background()
	database := openBlankFixture(t, New(), "semantic-immediate.db")
	connection, err := database.Connx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	holder, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := connection.ExecContext(ctx, "BEGIN IMMEDIATE"); !errors.Is(err, sqlite3.BUSY) {
		t.Fatalf("competing write before any holder SQL returned %v, want SQLite busy", err)
	}
}
