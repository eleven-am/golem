package catalog

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/vektah/gqlparser/v2/ast"
)

type schemaEncoder struct {
	schema                    *ast.Schema
	listBounds                map[string]int
	listDimensions            map[string][]int
	requireBounds             bool
	requireSingleMutationRoot bool
	definitions               map[string]JSONSchema
	variableDescriptions      map[string]string
	selections                int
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
		value, err := encoder.input(variable.Type, "$"+variable.Variable)
		if err != nil {
			return nil, err
		}
		if err := setDefault(value, variable.DefaultValue, variable.Type, "$"+variable.Variable); err != nil {
			return nil, err
		}
		description := documentDescription(variable.Description, variable.Comment)
		if description == "" {
			description = encoder.variableDescriptions[variable.Variable]
		}
		if description != "" {
			value["description"] = description
		}
		properties[variable.Variable] = value
		if variable.Type.NonNull && variable.DefaultValue == nil {
			required = append(required, variable.Variable)
		}
	}
	result := object(properties, required)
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
		return scalar(definition, path, !typ.NonNull)
	}
	value := JSONSchema{"$ref": "#/$defs/" + definition.Name}
	if _, found := encoder.definitions[definition.Name]; found {
		return nullable(value, !typ.NonNull), nil
	}
	encoder.definitions[definition.Name] = nil
	properties := make(map[string]JSONSchema, len(definition.Fields))
	var required []string
	oneOf := definition.Directives.ForName("oneOf") != nil
	for _, field := range definition.Fields {
		fieldPath := path + "." + field.Name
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
		if field.Description != "" {
			fieldValue["description"] = field.Description
		}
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

func scalar(definition *ast.Definition, path string, allowNull bool) (JSONSchema, error) {
	if definition.Kind == ast.Enum {
		values := make([]string, len(definition.EnumValues))
		for index, value := range definition.EnumValues {
			values[index] = value.Name
		}
		return nullable(JSONSchema{"type": "string", "enum": values}, allowNull), nil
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
		shape = JSONSchema{"type": "string", "pattern": `^(0|-?[1-9][0-9]{0,18})$`}
	case "Decimal":
		shape = JSONSchema{"type": "string", "pattern": `^(0|-?[1-9][0-9]{0,17}|-?(0|[1-9][0-9]{0,16})\.[0-9]{0,17}[1-9])$`}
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
