package catalog

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

var (
	bigIntPattern  = integerPattern()
	decimalPattern = portableDecimalPattern()
)

func integerPattern() string {
	// Match the magnitude of a 19-digit signed integer by admitting each
	// prefix strictly below its sign's boundary, plus the boundary itself.
	withinLimit := func(limit string) string {
		alternatives := []string{limit}
		for index, digit := range limit {
			lower := '0'
			if index == 0 {
				lower = '1'
			}
			if digit <= lower {
				continue
			}
			digits := string(lower)
			if digit-1 > lower {
				digits = fmt.Sprintf("[%c-%c]", lower, digit-1)
			}
			suffix := ""
			if remaining := len(limit) - index - 1; remaining > 0 {
				suffix = fmt.Sprintf("[0-9]{%d}", remaining)
			}
			alternatives = append(alternatives, limit[:index]+digits+suffix)
		}
		return "(?:" + strings.Join(alternatives, "|") + ")"
	}
	return `^(?:0|-?[1-9][0-9]{0,17}|` + withinLimit("9223372036854775807") + "|-" + withinLimit("9223372036854775808") + ")$"
}

func portableDecimalPattern() string {
	const precision = 18
	// A zero integer part does not contribute to precision. Nonzero
	// integers and fractions share the same 18-digit coefficient budget.
	alternatives := []string{`[1-9][0-9]{0,17}`, `0\.[0-9]{0,17}[1-9]`}
	for integerDigits := 1; integerDigits < precision; integerDigits++ {
		alternatives = append(alternatives, fmt.Sprintf(`[1-9][0-9]{%d}\.[0-9]{0,%d}[1-9]`,
			integerDigits-1, precision-integerDigits-1))
	}
	return "^(?:0|-?(?:" + strings.Join(alternatives, "|") + "))$"
}

type schemaEncoder struct {
	keepNull                  map[string]bool
	usedNullPaths             map[string]bool
	schema                    *ast.Schema
	jsonWire                  bool
	integerRanges             map[string]IntegerRange
	enumWireValues            map[string][]EnumWireValue
	listBounds                map[string]int
	listDimensions            map[string][]int
	requireBounds             bool
	requireDocumentation      bool
	requireSingleMutationRoot bool
	definitions               map[string]JSONSchema
	variableDescriptions      map[string]string
	selections                int
	singleRootDescription     string
}

func object(properties map[string]JSONSchema, required []string) JSONSchema {
	value := JSONSchema{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) != 0 {
		slices.Sort(required)
		value["required"] = required
	}
	return value
}

func nullable(schema JSONSchema, allowed bool) JSONSchema {
	if !allowed {
		return schema
	}
	return JSONSchema{"anyOf": []JSONSchema{schema, {"type": "null"}}}
}

func (encoder *schemaEncoder) variables(variables ast.VariableDefinitionList) (JSONSchema, error) {
	properties := make(map[string]JSONSchema, len(variables))
	var required []string
	for _, variable := range variables {
		path := "$" + variable.Variable
		inputType := *variable.Type
		if encoder.jsonWire {
			inputType.NonNull = true
		}
		value, err := encoder.input(&inputType, path)
		if err != nil {
			return nil, fmt.Errorf("line %d, variable %s: %w", variable.Position.Line, path, err)
		}
		if bounds, exists := encoder.integerRanges[variable.Variable]; exists {
			if inputType.Elem != nil || inputType.NamedType != "Int" || bounds.Minimum > bounds.Maximum {
				return nil, fmt.Errorf("MCP integer range %s requires an Int variable and an ordered range", path)
			}
			if variable.DefaultValue != nil {
				number, err := strconv.ParseInt(variable.DefaultValue.Raw, 10, 32)
				if err != nil || number < int64(bounds.Minimum) || number > int64(bounds.Maximum) {
					return nil, fmt.Errorf("MCP integer range %s excludes its default", path)
				}
			}
			value["minimum"], value["maximum"] = bounds.Minimum, bounds.Maximum
			value["x-golem-integer-range"] = true
		}
		if encoder.jsonWire && variable.DefaultValue != nil && variable.DefaultValue.Kind == ast.NullValue {
			return nil, fmt.Errorf("MCP JSON wire argument %s cannot default to null", path)
		}
		if err := setDefault(value, variable.DefaultValue, variable.Type, "$"+variable.Variable); err != nil {
			return nil, err
		}
		description := documentDescription(variable.Description, variable.Comment)
		if description == "" {
			description = encoder.variableDescriptions[variable.Variable]
		}
		if err := encoder.checkDescription(description, variable.Variable, path, variable.Position); err != nil {
			return nil, err
		}
		describeShape(value, description)
		properties[variable.Variable] = value
		if variable.Type.NonNull && variable.DefaultValue == nil {
			required = append(required, variable.Variable)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(encoder.integerRanges)) {
		if properties[name] == nil {
			return nil, fmt.Errorf("MCP integer range names unknown variable $%s", name)
		}
	}
	result := object(properties, required)
	if encoder.jsonWire && len(variables) != 0 {
		order := make([]string, len(variables))
		for index, variable := range variables {
			order[index] = variable.Variable
		}
		result["x-golem-argument-order"] = order
	}
	if len(encoder.definitions) != 0 {
		result["$defs"] = encoder.definitions
	}
	return result, nil
}

func (encoder *schemaEncoder) input(typ *ast.Type, path string) (JSONSchema, error) {
	if typ.Elem != nil {
		items, err := encoder.input(typ.Elem, path+"[]")
		if err != nil {
			return nil, err
		}
		return nullable(JSONSchema{"type": "array", "items": items}, !typ.NonNull), nil
	}
	definition := encoder.schema.Types[typ.NamedType]
	if definition.Kind != ast.InputObject {
		return encoder.scalar(definition, path, !typ.NonNull)
	}
	value := JSONSchema{"$ref": "#/$defs/" + definition.Name}
	if _, found := encoder.definitions[definition.Name]; found {
		return nullable(value, !typ.NonNull), nil
	}
	if err := encoder.checkDescription(definition.Description, definition.Name, definition.Name, nil); err != nil {
		return nil, err
	}
	encoder.definitions[definition.Name] = nil
	properties := make(map[string]JSONSchema, len(definition.Fields))
	var required []string
	oneOf := definition.Directives.ForName("oneOf") != nil
	for _, field := range definition.Fields {
		fieldPath := path + "." + field.Name
		if err := encoder.checkDescription(field.Description, field.Name, definition.Name+"."+field.Name, nil); err != nil {
			return nil, err
		}
		fieldType := *field.Type
		if oneOf {
			fieldType.NonNull = true
		}
		fieldValue, err := encoder.input(&fieldType, fieldPath)
		if err != nil {
			return nil, err
		}
		if err := setDefault(fieldValue, field.DefaultValue, &fieldType, fieldPath); err != nil {
			return nil, err
		}
		describeShape(fieldValue, field.Description)
		properties[field.Name] = fieldValue
		if !oneOf && fieldType.NonNull && field.DefaultValue == nil {
			required = append(required, field.Name)
		}
	}
	shape := object(properties, required)
	if oneOf {
		shape["minProperties"], shape["maxProperties"] = 1, 1
	}
	if definition.Description != "" {
		shape["description"] = definition.Description
	}
	encoder.definitions[definition.Name] = shape
	return nullable(value, !typ.NonNull), nil
}

func setDefault(schema JSONSchema, value *ast.Value, typ *ast.Type, path string) error {
	if value == nil {
		return nil
	}
	resolved, err := defaultValue(value, typ)
	if err != nil {
		return fmt.Errorf("MCP input %s default: %w", path, err)
	}
	schema["default"] = resolved
	return nil
}

func defaultValue(value *ast.Value, typ *ast.Type) (any, error) {
	if value.Kind == ast.NullValue {
		return nil, nil
	}
	if typ != nil && typ.Elem != nil {
		if value.Kind != ast.ListValue {
			single, err := defaultValue(value, typ.Elem)
			return []any{single}, err
		}
		result := make([]any, len(value.Children))
		for index, child := range value.Children {
			item, err := defaultValue(child.Value, typ.Elem)
			if err != nil {
				return nil, err
			}
			result[index] = item
		}
		return result, nil
	}
	switch value.Kind {
	case ast.IntValue, ast.FloatValue:
		if typ != nil {
			switch typ.NamedType {
			case "ID", "BigInt", "Decimal":
				return value.Raw, nil
			}
		}
		return json.Number(value.Raw), nil
	case ast.ObjectValue:
		result := make(map[string]any, len(value.Children))
		for _, child := range value.Children {
			item, err := defaultValue(child.Value, child.Value.ExpectedType)
			if err != nil {
				return nil, err
			}
			result[child.Name] = item
		}
		return result, nil
	case ast.ListValue:
		result := make([]any, len(value.Children))
		for index, child := range value.Children {
			item, err := defaultValue(child.Value, nil)
			if err != nil {
				return nil, err
			}
			result[index] = item
		}
		return result, nil
	default:
		return value.Value(nil)
	}
}

func (encoder *schemaEncoder) scalar(definition *ast.Definition, path string, allowNull bool) (JSONSchema, error) {
	if definition.Kind == ast.Enum {
		if err := encoder.checkDescription(definition.Description, definition.Name, definition.Name, nil); err != nil {
			return nil, err
		}
		members, err := encoder.enumMembers(definition)
		if err != nil {
			return nil, err
		}
		values := make([]string, len(members))
		choices := make([]JSONSchema, len(members))
		var documented bool
		for index, value := range members {
			if err := encoder.checkDescription(value.Description, value.Name, definition.Name+"."+value.Name, nil); err != nil {
				return nil, err
			}
			values[index] = value.Name
			choices[index] = JSONSchema{"const": value.Name}
			describeShape(choices[index], value.Description)
			documented = documented || value.Description != ""
		}
		shape := JSONSchema{"type": "string", "enum": values}
		if documented {
			shape["oneOf"] = choices
		}
		describeShape(shape, definition.Description)
		return nullable(shape, allowNull), nil
	}
	var shape JSONSchema
	switch definition.Name {
	case "String", "ID":
		shape = JSONSchema{"type": "string"}
	case "Boolean":
		shape = JSONSchema{"type": "boolean"}
	case "Int":
		shape = JSONSchema{"type": "integer", "minimum": -2147483648, "maximum": 2147483647}
	case "Float":
		shape = JSONSchema{"type": "number"}
	case "BigInt":
		shape = JSONSchema{"type": "string", "pattern": bigIntPattern}
	case "Decimal":
		shape = JSONSchema{"type": "string", "pattern": decimalPattern}
	case "UUID":
		shape = JSONSchema{"type": "string", "format": "uuid"}
	case "Date":
		shape = JSONSchema{"type": "string", "format": "date"}
	case "Time":
		shape = JSONSchema{"type": "string", "pattern": `^[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,6})?$`}
	case "DateTime":
		shape = JSONSchema{"type": "string", "format": "date-time"}
	case "Bytes":
		shape = JSONSchema{"type": "string", "contentEncoding": "base64"}
	case "JSON":
		if allowNull {
			return JSONSchema{}, nil
		}
		return JSONSchema{"not": JSONSchema{"type": "null"}}, nil
	default:
		return nil, fmt.Errorf("MCP schema %s: unsupported GraphQL type %s", path, definition.Name)
	}
	return nullable(shape, allowNull), nil
}
