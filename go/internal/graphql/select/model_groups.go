package selectset

import (
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

// CompileModelGroups compiles independent response projections against one
// model, assigning relation occurrences across the entire page envelope.
func CompileModelGroups(request Request, groups []ast.SelectionSet) ([]readir.Selection, [][]Slot, error) {
	entry := newCompiler(request)
	slots := make([][]Slot, len(groups))
	var projection []readir.Selection
	scalars := map[policyir.FieldID]bool{}
	for index, group := range groups {
		selected, response, err := entry.compileModel(request.Model, group, 1, map[string]bool{})
		if err != nil {
			return nil, nil, err
		}
		slots[index] = StableSlots(response)
		for _, selection := range selected {
			if selection.Kind() == readir.SelectScalar {
				if scalars[selection.FieldID()] {
					continue
				}
				scalars[selection.FieldID()] = true
			}
			projection = append(projection, selection)
		}
	}
	return projection, slots, nil
}
