package nestedwrites

import (
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

// Warning is one relation field whose client relation input offers nested
// actions that the target model offers through no GraphQL root operation.
type Warning struct {
	Model        string   `json:"model"`
	Field        string   `json:"field"`
	Target       string   `json:"target"`
	Actions      []string `json:"actions"`
	MissingRoots []string `json:"missingRoots"`
}

func missingRootWarnings(inputs []graphqlschema.RelationInput, compilation ir.CompilationIR) []Warning {
	operations := map[string][]ir.Operation{}
	for _, model := range compilation.Contract.Models {
		operations[model.GraphQLName] = model.Operations
	}
	inverse := inverseRelationFields(compilation.Model)
	warnings := []Warning{}
	for _, input := range inputs {
		warning := Warning{Model: input.Model, Field: input.Field, Target: input.Target, Actions: []string{}, MissingRoots: []string{}}
		for _, action := range append(append([]ir.RelationWriteAction(nil), input.CreateActions...), input.UpdateActions...) {
			root, writes := targetRootOperation(action, inverse[input.FieldID])
			if !writes || slices.Contains(operations[input.Target], root) || slices.Contains(warning.Actions, action.GraphQLName()) {
				continue
			}
			warning.Actions = append(warning.Actions, action.GraphQLName())
			if !slices.Contains(warning.MissingRoots, string(root)) {
				warning.MissingRoots = append(warning.MissingRoots, string(root))
			}
		}
		if len(warning.Actions) != 0 {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}

func inverseRelationFields(model ir.ModelIR) map[ir.FieldID]bool {
	inverse := map[ir.FieldID]bool{}
	for _, declaration := range model.Models {
		for _, field := range declaration.Fields {
			inverse[field.ID] = field.Relation != nil && field.Relation.Role == ir.RelationInverse
		}
	}
	return inverse
}

// targetRootOperation names the root operation of the target model that
// performs the same write as action. Connect, disconnect and set through an
// inverse (has_many or has_one) field rewrite the target rows' foreign key,
// so they are updates of the target; through a belongs_to field they change
// only the parent row.
func targetRootOperation(action ir.RelationWriteAction, inverse bool) (ir.Operation, bool) {
	switch action {
	case ir.RelationWriteCreate, ir.RelationWriteCreateMany, ir.RelationWriteConnectOrCreate:
		return ir.OperationCreate, true
	case ir.RelationWriteUpdate:
		return ir.OperationUpdate, true
	case ir.RelationWriteUpdateMany:
		return ir.OperationUpdateMany, true
	case ir.RelationWriteUpsert:
		return ir.OperationUpsert, true
	case ir.RelationWriteDelete:
		return ir.OperationDelete, true
	case ir.RelationWriteDeleteMany:
		return ir.OperationDeleteMany, true
	case ir.RelationWriteConnect, ir.RelationWriteDisconnect, ir.RelationWriteSet:
		return ir.OperationUpdate, inverse
	}
	return "", false
}
