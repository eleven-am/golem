package graphql

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/vektah/gqlparser/v2/ast"
)

type complexityPage struct {
	items string
	first int
}

func operationComplexity(set ast.SelectionSet, fragments ast.FragmentDefinitionList, variables map[string]any, bounds ListBounds, stack map[string]bool, introspection bool, page complexityPage) (int, error) {
	total := 0
	for _, selection := range set {
		switch value := selection.(type) {
		case *ast.Field:
			if !graphqlIncluded(value.Directives, variables) {
				continue
			}
			nested := introspection || introspectionRoot(value)
			var childPage complexityPage
			if !nested && value.ObjectDefinition != nil && value.ObjectDefinition.Name == "Query" {
				if items := bounds.pageItems[value.Name]; items != "" {
					if first, ok := exactComplexityTake(value.ArgumentMap(variables)["first"]); ok {
						childPage = complexityPage{items: items, first: first}
					}
				}
			}
			child, err := operationComplexity(value.SelectionSet, fragments, variables, bounds, stack, nested, childPage)
			if err != nil {
				return 0, err
			}
			multiplier := 1
			boundedLeaf := false
			if !nested && value.Definition != nil && value.Definition.Type != nil && value.Definition.Type.Elem != nil {
				key := value.ObjectDefinition.Name + "." + value.Name
				if bounds.fixed[key] {
					multiplier, boundedLeaf = bounds.entries[key], true
					if key == page.items {
						multiplier = min(multiplier, page.first)
					}
				} else if take, ok := exactComplexityTake(value.ArgumentMap(variables)["take"]); ok {
					multiplier = take
				} else if bound, declared := bounds.of(value.ObjectDefinition.Name, value.Name); declared {
					multiplier = bound
					boundedLeaf = true
				}
			}
			cost := 1
			if child != 0 {
				cost = saturatingAdd(cost, saturatingMultiply(child, multiplier))
			} else if boundedLeaf {
				cost = saturatingAdd(cost, multiplier)
			}
			total = saturatingAdd(total, cost)
		case *ast.InlineFragment:
			if !graphqlIncluded(value.Directives, variables) {
				continue
			}
			cost, err := operationComplexity(value.SelectionSet, fragments, variables, bounds, stack, introspection, page)
			if err != nil {
				return 0, err
			}
			total = saturatingAdd(total, cost)
		case *ast.FragmentSpread:
			if !graphqlIncluded(value.Directives, variables) {
				continue
			}
			fragment := fragments.ForName(value.Name)
			if fragment == nil || stack[value.Name] {
				return 0, fmt.Errorf("GraphQL fragment expansion is invalid")
			}
			stack[value.Name] = true
			cost, err := operationComplexity(fragment.SelectionSet, fragments, variables, bounds, stack, introspection, page)
			delete(stack, value.Name)
			if err != nil {
				return 0, err
			}
			total = saturatingAdd(total, cost)
		default:
			return 0, fmt.Errorf("GraphQL selection kind is invalid")
		}
	}
	return total, nil
}

func saturatingAdd(left, right int) int {
	if left > math.MaxInt-right {
		return math.MaxInt
	}
	return left + right
}

func saturatingMultiply(left, right int) int {
	if left == 0 || right == 0 {
		return 0
	}
	if left > math.MaxInt/right {
		return math.MaxInt
	}
	return left * right
}

func graphqlIncluded(directives ast.DirectiveList, variables map[string]any) bool {
	if directive := directives.ForName("skip"); directive != nil {
		if value, ok := directive.ArgumentMap(variables)["if"].(bool); ok && value {
			return false
		}
	}
	if directive := directives.ForName("include"); directive != nil {
		if value, ok := directive.ArgumentMap(variables)["if"].(bool); ok && !value {
			return false
		}
	}
	return true
}

func exactComplexityTake(value any) (int, bool) {
	var result int64
	switch value := value.(type) {
	case int:
		result = int64(value)
	case int32:
		result = int64(value)
	case int64:
		result = value
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0, false
		}
		result = parsed
	default:
		return 0, false
	}
	if result < 0 {
		result = -result
	}
	if result < 1 || result > int64(^uint(0)>>1) {
		return 0, false
	}
	return int(result), true
}
