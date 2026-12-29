package operation

import (
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestListBoundsForPrivateMutationOnlySchema(t *testing.T) {
	compiler := Compiler{compilation: ir.CompilationIR{Contract: ir.ContractIR{
		GraphQLTypes: []ir.GraphQLTypeDefinitionIR{{
			Kind: ir.GraphQLTypeObject, Name: "Export", Fields: []ir.GraphQLObjectFieldIR{{
				Name: "files", Type: ir.GraphQLTypeIR{Kind: ir.GraphQLTypeList, MaxItems: 5, Element: &ir.GraphQLTypeIR{Kind: ir.GraphQLTypeScalar, Name: "String"}},
			}},
		}},
	}}}
	const sdl = `type Query { golemMCPPlaceholder: Boolean }
type Mutation { export: Export }
type Export { files: [String!]! }`
	bounds, err := compiler.ListBoundsForSDL(sdl)
	if err != nil {
		t.Fatal(err)
	}
	if got := bounds["Export.files"].Maximum; got != 5 {
		t.Fatalf("private mutation list bound = %d, want 5", got)
	}
}
