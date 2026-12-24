package schema

import (
	"context"
	"strings"
	"testing"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
)

func TestRelationInputPlanRejectsAnUnavailableTargetAtEveryLevel(t *testing.T) {
	compiled := compile.Compile(context.Background(), compile.Config{Dir: "../../tooling/compiler/compile/testdata/social", Pattern: "."})
	if len(compiled.Diagnostics) != 0 || compiled.Compilation == nil {
		t.Fatalf("compile diagnostics = %#v", compiled.Diagnostics)
	}
	compilation := *compiled.Compilation
	models := map[compilerir.ModelID]compilerir.ModelDeclIR{}
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	relations := map[compilerir.RelationID]compilerir.RelationIR{}
	for _, relation := range compilation.Model.Relations {
		relations[relation.ID] = relation
	}
	contracts := map[compilerir.ModelID]compilerir.ModelContractIR{}
	for _, contract := range compilation.Contract.Models {
		contracts[contract.ModelID] = contract
	}
	view, field, targetID := firstVisibleRelation(t, compilation, models, relations)
	hiddenTarget := contracts[targetID]
	hiddenTarget.Exposed = false
	contracts[targetID] = hiddenTarget
	for _, level := range []compilerir.NestedWriteLevel{compilerir.NestedNone, compilerir.NestedConnect, compilerir.NestedWrite} {
		t.Run(string(level), func(t *testing.T) {
			levelView := view
			levelView.contract.Fields = append([]compilerir.FieldContractIR(nil), view.contract.Fields...)
			for index := range levelView.contract.Fields {
				if levelView.contract.Fields[index].FieldID == field.ID {
					levelView.contract.Fields[index].NestedWrites = level
				}
			}
			if _, err := planRelationInput(levelView, field, models, contracts); err == nil || !strings.Contains(err.Error(), "is unavailable") {
				t.Fatalf("planRelationInput error = %v, want unavailable target", err)
			}
		})
	}
}

func firstVisibleRelation(t *testing.T, compilation compilerir.CompilationIR, models map[compilerir.ModelID]compilerir.ModelDeclIR, relations map[compilerir.RelationID]compilerir.RelationIR) (modelView, compilerir.FieldIR, compilerir.ModelID) {
	t.Helper()
	for _, contract := range compilation.Contract.Models {
		model := models[contract.ModelID]
		for _, field := range model.Fields {
			fieldContract, ok := fieldContractByID(contract, field.ID)
			if field.Relation == nil || !ok || hidden(fieldContract.Modes) {
				continue
			}
			relation := relations[field.Relation.RelationID]
			targetID := relation.TargetModel
			if field.Relation.Role == compilerir.RelationInverse {
				targetID = relation.SourceModel
			}
			if targetID == model.ID {
				continue
			}
			return modelView{model: model, contract: contract, relations: relations}, field, targetID
		}
	}
	t.Fatal("social fixture has no visible relation")
	return modelView{}, compilerir.FieldIR{}, ""
}
