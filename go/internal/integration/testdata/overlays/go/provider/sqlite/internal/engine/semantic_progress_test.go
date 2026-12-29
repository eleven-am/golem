package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/physical"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	"github.com/jmoiron/sqlx"
)

type progressEmbedder struct {
	specification embedding.Specification
	documents     []string
	cancel        context.CancelFunc
}

func (provider *progressEmbedder) Specification() embedding.Specification {
	return provider.specification
}

func (provider *progressEmbedder) Embed(_ context.Context, inputs []embedding.Input) ([]embedding.Vector, error) {
	for _, input := range inputs {
		provider.documents = append(provider.documents, input.Text())
	}
	if provider.cancel != nil && len(provider.documents) == 2 {
		provider.cancel()
		return nil, context.Canceled
	}
	vector, err := embedding.NewVector([]float32{1, 0, 0})
	if err != nil {
		return nil, err
	}
	vectors := make([]embedding.Vector, len(inputs))
	for i := range vectors {
		vectors[i] = vector
	}
	return vectors, nil
}

func TestSQLiteSemanticBackfillResumesCommittedWorkAndReportsTrackedProgress(t *testing.T) {
	ctx := context.Background()
	provider := New()
	_, schema := legacyStateFixture(t, semanticstorage.StateVersionExactVectors)
	history, files := chainMigrationFixtures(t, canonicalEmptyMigrationSchema(t, schema), schema)
	database := openBlankFixture(t, provider, "semantic-resume.db")
	if err := provider.ApplyMigration(ctx, database, history, files); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO items(id,name) VALUES (1,'first'),(2,'second'),(3,'third'),(4,'fourth')`); err != nil {
		t.Fatal(err)
	}
	head := string(history.Entries[0].ChainHash)
	specification, err := embedding.NewSpecification("test", "model", "v1", 3, 1)
	if err != nil {
		t.Fatal(err)
	}
	managerFor := func(database *sqlx.DB, embedder *progressEmbedder, generation string) *semanticruntime.Manager {
		t.Helper()
		registry, err := embedding.NewRegistry(map[string]embedding.Provider{"content": embedder})
		if err != nil {
			t.Fatal(err)
		}
		inventory, err := semanticruntime.NewInventory(schema, registry)
		if err != nil {
			t.Fatal(err)
		}
		manager, err := semanticruntime.NewReviewedSQLiteManager(database, schema, inventory, generation, nil)
		if err != nil {
			t.Fatal(err)
		}
		return manager
	}
	backfill, cancel := context.WithCancel(ctx)
	defer cancel()
	first := &progressEmbedder{specification: specification, cancel: cancel}
	manager := managerFor(database, first, head)
	if err := manager.Refresh(backfill, fixtureItemTable, "related"); err == nil || backfill.Err() != context.Canceled {
		t.Fatalf("interrupted refresh: error=%v context=%v", err, backfill.Err())
	}
	if len(first.documents) != 2 || !strings.Contains(first.documents[0], "first") {
		t.Fatalf("unexpected interrupted input order: %v", first.documents)
	}
	var path string
	if err := database.GetContext(ctx, &path, `SELECT file FROM pragma_database_list WHERE name='main'`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := provider.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	second := &progressEmbedder{specification: specification}
	manager = managerFor(reopened, second, head)
	if got, err := manager.Progress(ctx, fixtureItemTable, "related"); err != nil || got != (golem.SemanticIndexProgress{Ready: 1}) {
		t.Fatalf("tracked progress on reopen = %+v, error=%v", got, err)
	}
	if pending, err := manager.RecoverPending(ctx); err != nil || len(pending) != 0 || len(second.documents) != 0 {
		t.Fatalf("pending recovery started a full backfill: pending=%v documents=%v error=%v", pending, second.documents, err)
	}
	if err := manager.Refresh(ctx, fixtureItemTable, "related"); err != nil {
		t.Fatal(err)
	}
	if len(second.documents) != 3 || strings.Contains(strings.Join(second.documents, "\n"), "first") {
		t.Fatalf("resume re-embedded committed work or missed unfinished work: %v", second.documents)
	}
	if got, err := manager.Progress(ctx, fixtureItemTable, "related"); err != nil || got != (golem.SemanticIndexProgress{Ready: 4}) {
		t.Fatalf("tracked progress after resume = %+v, error=%v", got, err)
	}

	descriptor, err := semanticstorage.Decode(schema.Extensions[0])
	if err != nil {
		t.Fatal(err)
	}
	state := physical.QuoteIdentifier(physical.PhysicalName(string(descriptor.Storage) + "_state"))
	for _, update := range []string{
		"SET status='pending' WHERE id=2",
		"SET status='failed' WHERE id=3",
		"SET space_fingerprint='obsolete' WHERE id=4",
	} {
		if _, err := reopened.ExecContext(ctx, "UPDATE "+state+" "+update); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := manager.Progress(ctx, fixtureItemTable, "related"); err != nil || got != (golem.SemanticIndexProgress{Ready: 1, Pending: 1, Failed: 1, Outdated: 1}) {
		t.Fatalf("tracked mixed progress = %+v, error=%v", got, err)
	}
	old := managerFor(reopened, second, strings.Repeat("0", 64))
	if got, err := old.Progress(ctx, fixtureItemTable, "related"); !errors.Is(err, semanticruntime.ErrStaleGeneration) || got != (golem.SemanticIndexProgress{}) {
		t.Fatalf("stale progress = %+v, error=%v", got, err)
	}
}
