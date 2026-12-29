package runtime

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// Progress returns aggregate tracked state from one statement snapshot.
func (manager *Manager) Progress(ctx context.Context, model ir.ModelID, name string) (golem.SemanticIndexProgress, error) {
	if manager == nil || ctx == nil || model == "" || name == "" {
		return golem.SemanticIndexProgress{}, fmt.Errorf("P9_SEMANTIC_RUNTIME: context, manager, model, and index are required")
	}
	index, ok := manager.index(model, name)
	if !ok {
		return golem.SemanticIndexProgress{}, fmt.Errorf("P9_SEMANTIC_SCHEMA: semantic index is absent")
	}

	fingerprint := manager.placeholder(1)
	current := "TRUE"
	args := []any{hex.EncodeToString(index.SpaceFingerprint[:])}
	if manager.reviewedGeneration != "" {
		current = manager.generationMatchesSQL(2)
		args = append(args, manager.reviewedGeneration)
	}
	statement := "SELECT " + current + " AS current_generation," +
		"COUNT(CASE WHEN space_fingerprint=" + fingerprint + " AND status='ready' THEN 1 END) AS ready," +
		"COUNT(CASE WHEN space_fingerprint=" + fingerprint + " AND status='pending' THEN 1 END) AS pending," +
		"COUNT(CASE WHEN space_fingerprint=" + fingerprint + " AND status='failed' THEN 1 END) AS failed," +
		"COUNT(CASE WHEN space_fingerprint<>" + fingerprint + " THEN 1 END) AS outdated" +
		" FROM " + manager.hidden(index, "_state")
	var row struct {
		golem.SemanticIndexProgress
		Current bool `db:"current_generation"`
	}
	if err := manager.database.GetContext(ctx, &row, statement, args...); err != nil {
		if generationErr := manager.checkGeneration(ctx, manager.database); errors.Is(generationErr, ErrStaleGeneration) {
			return golem.SemanticIndexProgress{}, generationErr
		}
		return golem.SemanticIndexProgress{}, fmt.Errorf("P9_SEMANTIC_PROGRESS: index state read failed: %w", err)
	}
	if !row.Current {
		return golem.SemanticIndexProgress{}, ErrStaleGeneration
	}
	return row.SemanticIndexProgress, nil
}
