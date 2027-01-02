package methods

import (
	"go/types"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// Only a direct built-in scalar can select its output nullability from the
// resolver result. List element witnesses and explicit NonNull stay exact.
func computedResultWitness(result *ir.GraphQLTypeIR, witness types.Type, signature *types.Signature, batched bool) types.Type {
	if result.Kind != ir.GraphQLTypeScalar || !result.Nullable || signature.Results().Len() != 2 {
		return witness
	}
	actual := signature.Results().At(0).Type()
	if batched {
		values, ok := actual.(*types.Map)
		if !ok {
			return witness
		}
		actual = values.Elem()
	}

	pointer := types.NewPointer(witness)
	result.Nullable = types.Identical(actual, pointer)
	if result.Nullable {
		return pointer
	}
	return witness
}

func graphQLTypeWitness(value types.Type, golemPath string) types.Type {
	named, _ := value.(*types.Named)
	if named == nil || named.Origin().Obj().Pkg() == nil || named.Origin().Obj().Pkg().Path() != golemPath || named.Origin().Obj().Name() != "GraphQLType" || named.TypeArgs().Len() != 1 {
		return nil
	}
	return named.TypeArgs().At(0)
}
