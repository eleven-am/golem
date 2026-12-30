package catalog

import (
	"fmt"
	"math"

	"github.com/vektah/gqlparser/v2/ast"
)

// EnumWireValue pairs an SDL member with its application value in declaration order.
type EnumWireValue struct {
	Name  string
	Value string
}

func (encoder *schemaEncoder) enumMembers(definition *ast.Definition) (ast.EnumValueList, error) {
	declared := encoder.enumWireValues[definition.Name]
	if !encoder.jsonWire || len(declared) == 0 {
		return definition.EnumValues, nil
	}
	if len(declared) != len(definition.EnumValues) {
		return nil, fmt.Errorf("MCP enum %s has incomplete wire values", definition.Name)
	}
	members := make(ast.EnumValueList, len(declared))
	for index, value := range declared {
		member := definition.EnumValues.ForName(value.Name)
		if member == nil {
			return nil, fmt.Errorf("MCP enum %s has an unknown wire member %s", definition.Name, value.Name)
		}
		members[index] = member
	}
	return members, nil
}

func (encoder *schemaEncoder) outputScalar(definition *ast.Definition, path string, allowNull bool) (JSONSchema, error) {
	if !encoder.jsonWire {
		return encoder.scalar(definition, path, allowNull)
	}
	if definition.Name == "BigInt" {
		return nullable(JSONSchema{
			"type": "integer", "minimum": int64(math.MinInt64), "maximum": int64(math.MaxInt64),
			"x-golem-bigint": true,
		}, allowNull), nil
	}
	wireValues := encoder.enumWireValues[definition.Name]
	if definition.Kind != ast.Enum || len(wireValues) == 0 {
		return encoder.scalar(definition, path, allowNull)
	}
	shape, err := encoder.scalar(definition, path, false)
	if err != nil {
		return nil, err
	}
	values := shape["enum"].([]string)
	choices, _ := shape["oneOf"].([]JSONSchema)
	mapping := make(map[string]string, len(values))
	used := make(map[string]bool, len(values))
	for index, member := range wireValues {
		if used[member.Value] {
			return nil, fmt.Errorf("MCP output %s: %s.%s requires a distinct enum wire value", path, definition.Name, member.Name)
		}
		mapping[member.Name], used[member.Value] = member.Value, true
		values[index] = member.Value
		if len(choices) != 0 {
			choices[index]["const"] = member.Value
		}
	}
	shape["x-golem-enum-wire"] = mapping
	return nullable(shape, allowNull), nil
}
