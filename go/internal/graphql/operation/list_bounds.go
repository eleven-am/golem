package operation

import (
	"slices"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

// ListBound describes the enforced output bound on a list field. PageRoot is
// the generated root whose first argument controls a page's items.
type ListBound struct {
	Maximum     int
	TakeBounded bool
	PageRoot    string
}

func (c *Compiler) ListBounds() (map[string]ListBound, error) {
	reachable, err := graphqlschema.ReachableTypes(c.compilation)
	if err != nil {
		return nil, err
	}
	return c.listBounds(reachable), nil
}

// ListBoundsForSDL calculates bounds for a private execution schema that has
// already been rendered. A mutation-only schema can contain a structural Query root.
func (c *Compiler) ListBoundsForSDL(sdl string) (map[string]ListBound, error) {
	reachable, err := graphqlschema.ReachableSDLTypes(sdl)
	if err != nil {
		return nil, err
	}
	return c.listBounds(reachable), nil
}

func (c *Compiler) listBounds(reachable map[string]bool) map[string]ListBound {
	bounds := map[string]ListBound{}
	if c.analytics != nil {
		for root, maximum := range c.analytics.GroupRootMaxima() {
			bounds["Query."+root] = ListBound{Maximum: maximum, TakeBounded: true}
		}
	}
	for _, operation := range c.compilation.Contract.CustomOperations {
		if _, searchTake := graphqlextension.SearchTakeDefault(c.compilation, operation); searchTake {
			continue
		}
		if capacity, _ := operation.Result.CompositeListCapacity(); operation.Result.Kind == compilerir.GraphQLTypeList {
			bounds[rootTypeName(operation.Operation)+"."+operation.Name] = ListBound{Maximum: capacity}
		}
	}
	for _, definition := range c.compilation.Contract.GraphQLTypes {
		if definition.Kind != compilerir.GraphQLTypeObject || !reachable[definition.Name] {
			continue
		}
		for _, field := range definition.Fields {
			if capacity, _ := field.Type.CompositeListCapacity(); field.Type.Kind == compilerir.GraphQLTypeList {
				bounds[definition.Name+"."+field.Name] = ListBound{Maximum: capacity}
			}
		}
	}
	for _, contract := range c.compilation.Contract.Models {
		if !reachable[contract.GraphQLName] {
			continue
		}
		if pageType := contract.GraphQLName + "ListPage"; reachable[pageType] && contract.Exposed && slices.Contains(contract.Operations, compilerir.OperationFindMany) {
			_, maximum := contract.Limits.GeneratedListPageSizes()
			bounds[pageType+".items"] = ListBound{Maximum: int(maximum), PageRoot: contract.Roots.FindMany}
		}
		for _, field := range contract.Computed {
			if capacity, _ := field.Result.CompositeListCapacity(); field.Result.Kind == compilerir.GraphQLTypeList {
				bounds[contract.GraphQLName+"."+field.Name] = ListBound{Maximum: capacity}
			}
		}
	}
	return bounds
}

func rootTypeName(kind compilerir.CustomOperationKind) string {
	if kind == compilerir.CustomOperationMutation {
		return "Mutation"
	}
	return "Query"
}
