package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/internal/physical"
	semantickey "github.com/eleven-am/golem/go/internal/semantic/key"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
)

func TestSQLiteSemanticBackgroundWritesUseStandaloneAdmission(t *testing.T) {
	ctx := context.Background()
	provider := New()
	_, schema := legacyStateFixture(t, semanticstorage.StateVersionExactVectors)
	history, files := chainMigrationFixtures(t, canonicalEmptyMigrationSchema(t, schema), schema)
	database := openBlankFixture(t, provider, "semantic-writer-admission.db")
	if err := provider.ApplyMigration(ctx, database, history, files); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO items(id,name) VALUES (1,'indexed')`); err != nil {
		t.Fatal(err)
	}
	specification, err := embedding.NewSpecification("test", "model", "v1", 3, 8)
	if err != nil {
		t.Fatal(err)
	}
	held, refused, embedded := false, true, false
	acquired, released := 0, 0
	registry, err := embedding.NewRegistry(map[string]embedding.Provider{"content": lifecycleEmbedder{
		specification: specification,
		onEmbed: func() {
			if held {
				t.Fatal("embedding owns the writer slot")
			}
			embedded = true
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := semanticruntime.NewInventory(schema, registry)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := semanticruntime.NewReviewedSQLiteManager(database, schema, inventory, string(history.Entries[0].ChainHash),
		func(context.Context) (func(), error) {
			if held || !embedded {
				t.Fatal("semantic state writer acquired the slot at the wrong boundary")
			}
			if refused {
				return nil, context.DeadlineExceeded
			}
			acquired++
			held = true
			return func() {
				released++
				held = false
			}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Refresh(ctx, fixtureItemTable, "related"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("refused vector writer = %v, want the admission error", err)
	}
	descriptor, err := semanticstorage.Decode(schema.Extensions[0])
	if err != nil {
		t.Fatal(err)
	}
	vectorTable := physical.QuoteIdentifier(physical.PhysicalName(string(descriptor.Storage) + "_vec"))
	var count int
	if err := database.GetContext(ctx, &count, "SELECT count(*) FROM "+vectorTable); err != nil || count != 0 {
		t.Fatalf("refused vector write: vectors=%d error=%v", count, err)
	}
	refused = false
	if err := manager.Refresh(ctx, fixtureItemTable, "related"); err != nil {
		t.Fatal(err)
	}
	if acquired != 1 || released != 1 || held {
		t.Fatalf("vector store acquired=%d released=%d held=%t", acquired, released, held)
	}

	transaction, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.Rollback()
	identity := []any{int64(1)}
	key, err := semantickey.Encode(identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.MarkStale(ctx, transaction, fixtureItemTable, 100, []semanticruntime.MarkRecord{{Key: key, Identity: identity}}); err != nil {
		t.Fatal(err)
	}
	if err := transaction.Commit(); err != nil {
		t.Fatal(err)
	}
	if acquired != 1 {
		t.Fatalf("ambient mark reacquired writer admission: %d", acquired)
	}
	if pending, err := manager.Drain(ctx, fixtureItemTable, "related"); err != nil || pending {
		t.Fatalf("unchanged drain pending=%t error=%v", pending, err)
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM items WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := manager.Refresh(ctx, fixtureItemTable, "related"); err != nil {
		t.Fatal(err)
	}
	if acquired != 3 || released != 3 || held {
		t.Fatalf("standalone state and deletion acquired=%d released=%d held=%t", acquired, released, held)
	}
	if err := database.GetContext(ctx, &count, "SELECT count(*) FROM "+vectorTable); err != nil || count != 0 {
		t.Fatalf("vector cleanup: vectors=%d error=%v", count, err)
	}
}
