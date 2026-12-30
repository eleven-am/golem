package methods

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/types"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlscalar "github.com/eleven-am/golem/go/internal/graphql/scalar"
	gql "github.com/vektah/gqlparser/v2/ast"
)

func (in *interpreter) staticMCPScalar(call *ast.CallExpr, typ types.Type, wire ir.GraphQLTypeIR) (*gql.Value, bool) {
	const code = "P14_MCP_COMPUTED_ARGUMENT"
	if wire.Kind != ir.GraphQLTypeScalar || !types.Identical(in.pkg.TypesInfo.TypeOf(call), typ) {
		in.errorAt(code, "MCPScalar must use the exact Go type of the computed scalar argument", call)
		return nil, false
	}
	if len(call.Args) != 1 || call.Ellipsis.IsValid() {
		in.errorAt(code, "MCPScalar requires one constant string", call)
		return nil, false
	}
	text, constant := in.constString(call.Args[0])
	if !constant {
		in.errorAt(code, "MCPScalar requires a constant string", call.Args[0])
		return nil, false
	}
	value, err := mcpGraphQLScalarLiteral(wire.Name, text)
	if err != nil {
		in.errorAt(code, fmt.Sprintf("MCPScalar %s: %v", wire.Name, err), call.Args[0])
		return nil, false
	}
	return value, true
}

func mcpGraphQLScalarLiteral(name, text string) (*gql.Value, error) {
	switch name {
	case "UUID":
		if _, err := graphqlscalar.UUID(text); err != nil {
			return nil, err
		}
	case "Decimal":
		if _, err := graphqlscalar.Decimal(text); err != nil {
			return nil, err
		}
	case "Date":
		if _, err := graphqlscalar.Date(text); err != nil {
			return nil, err
		}
	case "Time":
		if _, err := graphqlscalar.Time(text); err != nil {
			return nil, err
		}
	case "DateTime":
		if _, err := graphqlscalar.DateTime(text); err != nil {
			return nil, err
		}
	case "JSON":
		value, err := graphqlscalar.JSON([]byte(text), graphqlscalar.JSONLimits{})
		if err != nil {
			return nil, err
		}
		if value == nil {
			return nil, fmt.Errorf("use NullInputValue for an explicit null argument")
		}
		if _, err := golem.ParseJSON([]byte(text)); err != nil {
			return nil, fmt.Errorf("invalid JSON document: object keys must be unique and numbers must be valid")
		}
		// Computed argument coercion checks this encoding after reading the literal.
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		if _, err := graphqlscalar.JSON(encoded, graphqlscalar.JSONLimits{}); err != nil {
			return nil, err
		}
		return mcpJSONLiteral(value)
	default:
		return nil, fmt.Errorf("this Go scalar type does not use a textual MCPScalar literal")
	}
	return &gql.Value{Kind: gql.StringValue, Raw: text}, nil
}

var mcpJSONKey = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

func mcpJSONLiteral(value any) (*gql.Value, error) {
	switch value := value.(type) {
	case nil:
		return &gql.Value{Kind: gql.NullValue, Raw: "null"}, nil
	case bool:
		if value {
			return &gql.Value{Kind: gql.BooleanValue, Raw: "true"}, nil
		}
		return &gql.Value{Kind: gql.BooleanValue, Raw: "false"}, nil
	case string:
		return &gql.Value{Kind: gql.StringValue, Raw: value}, nil
	case json.Number:
		kind := gql.IntValue
		if strings.ContainsAny(string(value), ".eE") {
			kind = gql.FloatValue
		}
		return &gql.Value{Kind: kind, Raw: string(value)}, nil
	case []any:
		list := &gql.Value{Kind: gql.ListValue}
		for _, element := range value {
			child, err := mcpJSONLiteral(element)
			if err != nil {
				return nil, err
			}
			list.Children = append(list.Children, &gql.ChildValue{Value: child})
		}
		return list, nil
	case map[string]any:
		object := &gql.Value{Kind: gql.ObjectValue}
		for _, name := range slices.Sorted(maps.Keys(value)) {
			if !mcpJSONKey.MatchString(name) {
				return nil, fmt.Errorf("JSON object keys must be valid GraphQL field names")
			}
			child, err := mcpJSONLiteral(value[name])
			if err != nil {
				return nil, err
			}
			object.Children = append(object.Children, &gql.ChildValue{Name: name, Value: child})
		}
		return object, nil
	default:
		return nil, fmt.Errorf("unsupported JSON value")
	}
}
