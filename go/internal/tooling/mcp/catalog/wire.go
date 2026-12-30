package catalog

import (
	"fmt"
	"math"

	"github.com/vektah/gqlparser/v2/ast"
)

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
	for index, name := range values {
		wire, declared := wireValues[name]
		if !declared || used[wire] {
			return nil, fmt.Errorf("MCP output %s: %s.%s requires a distinct enum wire value", path, definition.Name, name)
		}
		mapping[name], used[wire] = wire, true
		values[index] = wire
		if len(choices) != 0 {
			choices[index]["const"] = wire
		}
	}
	shape["x-golem-enum-wire"] = mapping
	return nullable(shape, allowNull), nil
}
