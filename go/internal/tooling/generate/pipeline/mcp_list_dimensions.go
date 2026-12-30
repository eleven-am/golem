package pipeline

import (
	"fmt"
	"strconv"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

func declaredProjectionListDimensions(compilation ir.CompilationIR) map[string][]int {
	result := make(map[string][]int)
	register := func(parent, name string, value ir.GraphQLTypeIR) {
		coordinate := parent + "." + name
		for _, maximum := range value.ListMaxima() {
			result[coordinate] = append(result[coordinate], int(maximum))
		}
	}
	for _, model := range compilation.Contract.Models {
		for _, field := range model.Computed {
			register(model.GraphQLName, field.Name, field.Result)
		}
	}
	for _, object := range compilation.Contract.GraphQLTypes {
		if object.Kind == ir.GraphQLTypeObject {
			for _, field := range object.Fields {
				register(object.Name, field.Name, field.Type)
			}
		}
	}
	return result
}

func selectedProjectionListDimensions(coordinate string, field *ast.Field, declared map[string][]int) ([]int, error) {
	if limits := declared[coordinate]; len(limits) != 0 {
		for _, limit := range limits {
			if limit <= 0 {
				return nil, fmt.Errorf("projected field %s requires a declared list bound", coordinate)
			}
		}
		return limits, nil
	}
	take := field.Arguments.ForName("take")
	if take == nil || take.Value.Kind != ast.IntValue {
		return nil, fmt.Errorf("projected field %s requires a fixed list limit", coordinate)
	}
	limit, err := strconv.Atoi(take.Value.Raw)
	if err != nil || limit <= 0 {
		return nil, fmt.Errorf("projected field %s has an invalid list limit", coordinate)
	}
	return []int{limit}, nil
}
