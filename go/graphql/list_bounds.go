package graphql

import (
	"fmt"
	"sort"

	graphqloperation "github.com/eleven-am/golem/go/internal/graphql/operation"
	"github.com/vektah/gqlparser/v2/ast"
)

type ListBounds struct {
	entries   map[string]int
	fixed     map[string]bool
	pageItems map[string]string
}

func generatedListBounds(entries map[string]graphqloperation.ListBound) ListBounds {
	bounds := ListBounds{entries: make(map[string]int, len(entries)), fixed: make(map[string]bool, len(entries)), pageItems: map[string]string{}}
	for key, bound := range entries {
		bounds.entries[key], bounds.fixed[key] = bound.Maximum, !bound.TakeBounded
		if bound.PageRoot != "" {
			bounds.pageItems[bound.PageRoot] = key
		}
	}
	return bounds
}

// NewListBounds snapshots fixed upper bounds for output lists. An application
// argument named take does not establish an enforced output limit.
func NewListBounds(entries map[string]int) ListBounds {
	copied := make(map[string]int, len(entries))
	fixed := make(map[string]bool, len(entries))
	for key, bound := range entries {
		copied[key] = bound
		fixed[key] = true
	}
	return ListBounds{entries: copied, fixed: fixed}
}

func (bounds ListBounds) of(parent, field string) (int, bool) {
	bound, ok := bounds.entries[parent+"."+field]
	return bound, ok
}

func undefaultedLists(schema *ast.Schema, compositeOnly bool) map[string]bool {
	required := map[string]bool{}
	for _, definition := range schema.Types {
		if definition.Kind != ast.Object && definition.Kind != ast.Interface {
			continue
		}
		for _, field := range definition.Fields {
			if field.Type == nil || field.Type.Elem == nil || isIntrospectionName(definition.Name) || isIntrospectionName(field.Name) {
				continue
			}
			element := schema.Types[field.Type.Name()]
			if element == nil || compositeOnly && !element.IsCompositeType() {
				continue
			}
			if take := field.Arguments.ForName("take"); take != nil && take.DefaultValue != nil {
				continue
			}
			required[definition.Name+"."+field.Name] = true
		}
	}
	return required
}

func isIntrospectionName(name string) bool {
	return len(name) >= 2 && name[:2] == "__"
}

func validateListBounds(schema *ast.Schema, bounds ListBounds) error {
	// Composite lists always need a bound. Scalar lists may also carry an
	// explicit output bound, as declared custom and DTO fields do.
	required := undefaultedLists(schema, true)
	allowed := undefaultedLists(schema, false)
	keys := make([]string, 0, len(required))
	for key := range required {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, declared := bounds.entries[key]; !declared {
			return fmt.Errorf("GraphQL executor declares no list bound for %s, a list without a take default", key)
		}
	}
	declared := make([]string, 0, len(bounds.entries))
	for key := range bounds.entries {
		declared = append(declared, key)
	}
	sort.Strings(declared)
	for _, key := range declared {
		if !allowed[key] {
			return fmt.Errorf("GraphQL executor declares a list bound for %s, which is not a list without a take default", key)
		}
		if bounds.entries[key] < 1 {
			return fmt.Errorf("GraphQL executor list bound for %s must be at least 1", key)
		}
	}
	for root, key := range bounds.pageItems {
		if schema.Query == nil {
			return fmt.Errorf("GraphQL page bound %s has no query root", key)
		}
		field := schema.Query.Fields.ForName(root)
		if field == nil || field.Type == nil || field.Type.Elem != nil || field.Type.Name()+".items" != key || !bounds.fixed[key] {
			return fmt.Errorf("GraphQL page bound %s does not match query root %s", key, root)
		}
		first := field.Arguments.ForName("first")
		if first == nil || first.Type.NamedType != "Int" || first.DefaultValue == nil {
			return fmt.Errorf("GraphQL page root %s needs a default first argument", root)
		}
	}
	return nil
}
