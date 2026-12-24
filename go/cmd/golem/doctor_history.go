package main

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
	"github.com/eleven-am/golem/go/internal/tooling/migration/workflow"
)

// doctorHistory is the reviewed migration history doctor diagnoses: the loaded
// state, or why it cannot be loaded, and the selected provider's history when
// it has reviewed entries.
type doctorHistory struct {
	state    workflow.State
	loadErr  error
	selected workflow.History
}

// diagnoseHistory loads the reviewed migration history the way generation
// does and reports it incomplete when the module has none or it has no
// reviewed entries for the selected provider, and invalid when it cannot be
// loaded.
func diagnoseHistory(ctx context.Context, output *doctorOutput, moduleDir, migrationRoot string, analysis *pipeline.Analysis, provider ir.Provider) doctorHistory {
	state, err := loadGenerationHistory(ctx, moduleDir, migrationRoot, analysis)
	history := doctorHistory{state: state, loadErr: err}
	if errors.Is(err, errNoReviewedHistory) {
		output.incompleteHistory()
		return history
	}
	if err != nil {
		output.invalidHistory()
		return history
	}
	selected, exists := state.Histories[provider]
	if !exists || len(selected.Manifest.Entries) == 0 {
		output.incompleteHistory()
		return history
	}
	history.selected = selected
	return history
}
