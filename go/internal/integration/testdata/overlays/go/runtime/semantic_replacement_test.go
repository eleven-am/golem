package runtime

import (
	"context"
	"testing"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	"github.com/eleven-am/golem/go/queue"
	"github.com/jmoiron/sqlx"
)

func TestSemanticSameNameReplacementFencesOldInFlightDrain(t *testing.T) {
	ctx := context.Background()
	fixture := newSemanticJobFixture(t, nil)
	if _, err := fixture.database.Exec(`ALTER TABLE posts ADD COLUMN body TEXT; UPDATE posts SET body='replacement'; UPDATE posts SET title='changed alpha' WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	fixture.mark(t, "a")
	var stateDDL, vectorDDL string
	if err := fixture.database.Get(&stateDDL, `SELECT sql FROM sqlite_schema WHERE name=?`, semanticJobStateTable); err != nil {
		t.Fatal(err)
	}
	if err := fixture.database.Get(&vectorDDL, `SELECT sql FROM sqlite_schema WHERE name=?`, semanticJobVectorTable); err != nil {
		t.Fatal(err)
	}

	// Same model, logical name and extension ID, with a different source field.
	schema := semanticJobPhysicalSchema(t)
	schema.Tables[0].Columns = append(schema.Tables[0].Columns, physical.PhysicalColumn{ID: "body", Name: "body", Ordinal: 2, Nullable: true, Storage: physical.StorageType{Kind: physical.StorageSQLiteText}})
	payload, err := semanticcontract.Encode(semanticcontract.Index{Name: "related", Space: "content", Dimensions: 3, Fields: []string{"body"}, Metric: "cosine"})
	if err != nil {
		t.Fatal(err)
	}
	previous := schema.Extensions[0]
	schema.Extensions[0], err = semanticstorage.Lower(ir.ProviderExtensionIR{ID: previous.ID, Provider: ir.SQLite, Kind: semanticcontract.IndexKind, Version: 1, Owner: ir.ObjectID(semanticJobModelID()), Payload: payload}, schema.Tables[0])
	if err != nil {
		t.Fatal(err)
	}
	registry, err := embedding.NewRegistry(map[string]embedding.Provider{"content": fixture.embedder})
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := semanticruntime.NewInventory(schema, registry)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := semanticruntime.NewManager(fixture.database, ir.SQLite, schema, inventory)
	if err != nil {
		t.Fatal(err)
	}

	replaced := false
	fixture.embedder.beforeEmbed = func(database *sqlx.DB) {
		if replaced {
			return
		}
		replaced = true
		// Simulate the reviewed physical rewrite synchronously after the old
		// drain has read its source and before the embedding result is returned.
		transaction, err := database.BeginTxx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer transaction.Rollback()
		for _, statement := range []string{`DROP TABLE "` + semanticJobVectorTable + `"`, `DROP TABLE "` + semanticJobStateTable + `"`, stateDDL, vectorDDL} {
			if _, err := transaction.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		if err := transaction.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	oldPayload := semanticJobFor(fixture.app.semantic.IndexRefs()[0])
	_ = fixture.app.runSemanticDrain(ctx, queue.Job[semanticJob]{Payload: oldPayload})
	fixture.embedder.beforeEmbed = nil
	if !replaced {
		t.Fatal("old drain did not reach the embedding boundary")
	}
	var count int
	if err := fixture.database.Get(&count, `SELECT count(*) FROM "`+semanticJobVectorTable+`"`); err != nil {
		t.Fatal(err)
	}
	if err := replacement.Refresh(ctx, semanticJobModelID(), "related"); err != nil {
		t.Fatalf("replacement projection could not backfill: %v", err)
	}
	if count != 0 {
		t.Errorf("old drain wrote %d vectors into the replacement projection", count)
	}
	active := &App[testPrincipal, testActor]{semantic: replacement}
	currentPayload := semanticJobFor(replacement.IndexRefs()[0])
	if oldPayload.Projection == "" || currentPayload.Projection == "" {
		t.Fatal("semantic job projection is empty")
	}
	if err := active.semanticJobTarget(currentPayload); err != nil {
		t.Fatalf("replacement rejected its own job: %v", err)
	}
	for name, run := range map[string]func(context.Context, queue.Job[semanticJob]) error{
		semanticDrainJobType:     active.runSemanticDrain,
		semanticReconcileJobType: active.runSemanticReconcile,
	} {
		if semanticJobKey(name, oldPayload) == semanticJobKey(name, currentPayload) {
			t.Errorf("%s dedupes the replacement with the old projection", name)
		}
		for _, payload := range []semanticJob{oldPayload, {Model: oldPayload.Model, Index: oldPayload.Index}} {
			outcome := queue.Classify(run(ctx, queue.Job[semanticJob]{Payload: payload}))
			if outcome.Resolution != queue.ResolutionFailed {
				t.Errorf("%s accepted a stale job (resolution %q)", name, outcome.Resolution)
			}
		}
	}
}
