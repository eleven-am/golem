package runtime

import (
	"context"
	"reflect"
	"slices"

	"github.com/eleven-am/golem/go/golem"
	readplan "github.com/eleven-am/golem/go/internal/read/plan"
)

// ExecuteGeneratedListPage executes a fixed generated list read. The page order
// is authorized before SQL and read hooks may narrow filters while preserving
// the page position, lookahead and key projection.
func (caller *Caller[P, A]) ExecuteGeneratedListPage(ctx context.Context, request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	return callerExecuteFrozenRead(ctx, caller, request, func(transformed golem.FrozenReadRequest, prepared PreparedRead) error {
		if !generatedPageReadPreserved(request, transformed) {
			return golem.RuntimeReadError(golem.CodeBadUserInput, "findMany", request.ModelID(), golem.FieldID{}, "a read hook changed the generated page boundary", nil)
		}
		if err := readplan.CheckGeneratedPageOrder(caller.app.registry, prepared.policies, prepared.request.ModelID(), prepared.request.OrderBy()); err != nil {
			return publicPlanError(prepared, err)
		}
		return nil
	})
}

func generatedPageReadPreserved(original, transformed golem.FrozenReadRequest) bool {
	if original.Operation() != golem.ReadFindMany || transformed.Operation() != original.Operation() || transformed.ModelID() != original.ModelID() {
		return false
	}
	order := original.OrderBy()
	if len(order) == 0 || !slices.Equal(order, transformed.OrderBy()) {
		return false
	}
	first, bounded := original.Take()
	transformedTake, transformedBounded := transformed.Take()
	if !bounded || !transformedBounded || first <= 1 || first != transformedTake {
		return false
	}
	if _, skipped := transformed.Skip(); skipped || len(transformed.Distinct()) != 0 {
		return false
	}
	if _, cursor := transformed.Cursor(); cursor {
		return false
	}
	before, beforeSeek := original.Seek()
	after, afterSeek := transformed.Seek()
	if beforeSeek != afterSeek || beforeSeek && !reflect.DeepEqual(before, after) {
		return false
	}
	selections := transformed.Selection()
	for _, term := range order {
		if !slices.ContainsFunc(selections, func(selection golem.FrozenReadSelection) bool {
			return !selection.IsRelation() && selection.FieldID() == term.FieldID()
		}) {
			return false
		}
	}
	return true
}
