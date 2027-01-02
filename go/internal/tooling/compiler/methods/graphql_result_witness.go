package methods

import (
	"go/types"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// computedResultWitness infers nullability for a direct built-in scalar.
// List elements and explicit NonNull keep their declared witnesses.
func computedResultWitness(result ir.GraphQLTypeIR, witness types.Type, signature *types.Signature, batched bool) (types.Type, bool) {
	if result.Kind != ir.GraphQLTypeScalar || !result.Nullable || signature.Results().Len() != 2 {
		return witness, result.Nullable
	}
	actual := signature.Results().At(0).Type()
	if batched {
		values, ok := actual.(*types.Map)
		if !ok {
			return witness, result.Nullable
		}
		actual = values.Elem()
	}

	pointer := types.NewPointer(witness)
	if types.Identical(actual, pointer) {
		return pointer, true
	}
	return witness, false
}

func graphQLTypeWitness(value types.Type, golemPath string) types.Type {
	named, _ := value.(*types.Named)
	if named == nil || named.Origin().Obj().Pkg() == nil || named.Origin().Obj().Pkg().Path() != golemPath || named.Origin().Obj().Name() != "GraphQLType" || named.TypeArgs().Len() != 1 {
		return nil
	}
	return named.TypeArgs().At(0)
}
