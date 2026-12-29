package runtime

import (
	"context"
	"testing"

	"github.com/eleven-am/golem/go/golem"
)

func TestAppSemanticIndexProgressReportsOnlyTrackedState(t *testing.T) {
	fixture := newSemanticJobFixture(t, nil)
	ctx := context.Background()
	if _, err := fixture.database.ExecContext(ctx, `INSERT INTO posts (id,title) VALUES ('untracked','untracked input')`); err != nil {
		t.Fatal(err)
	}
	progress, err := fixture.app.SemanticIndexProgress(ctx, semanticJobModel, "related")
	if err != nil || progress != (golem.SemanticIndexProgress{Ready: 2}) {
		t.Fatalf("app semantic progress=%+v error=%v", progress, err)
	}
	if _, err := fixture.app.SemanticIndexProgress(ctx, semanticJobModel, "unknown"); err == nil {
		t.Fatal("unknown index appeared to have progress")
	}
}
