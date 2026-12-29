package runtime

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
)

// SemanticIndexProgress reports tracked aggregate state for one declared index.
// This application capability does not expose source identities or text.
func (app *App[P, A]) SemanticIndexProgress(ctx context.Context, model golem.ModelID, name string) (golem.SemanticIndexProgress, error) {
	if app == nil || app.semantic == nil {
		return golem.SemanticIndexProgress{}, fmt.Errorf("P9_SEMANTIC_RUNTIME: application is required")
	}
	return app.semantic.Progress(ctx, semanticIndexModel(model), name)
}
