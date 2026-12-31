package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/internal/graphql/scalar"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/graphql"
	"github.com/eleven-am/golem/go/internal/mcpinput"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type jsonWire struct {
	input  wireShape
	output wireShape
}

type wireShape struct {
	ArgumentOrder []string             `json:"x-golem-argument-order"`
	Type          string               `json:"type"`
	Format        string               `json:"format"`
	Properties    map[string]wireShape `json:"properties"`
	Items         *wireShape           `json:"items"`
	AnyOf         []wireShape          `json:"anyOf"`
	Minimum       *json.Number         `json:"minimum"`
	Maximum       *json.Number         `json:"maximum"`
	IntegerRange  bool                 `json:"x-golem-integer-range"`
	BigInt        bool                 `json:"x-golem-bigint"`
	OmitNull      bool                 `json:"x-golem-omit-null"`
	Enum          []string             `json:"enum"`
	EnumWire      map[string]string    `json:"x-golem-enum-wire"`
}

func compileJSONWire(input, output json.RawMessage) (*jsonWire, error) {
	var wire jsonWire
	if err := json.Unmarshal(input, &wire.input); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(output, &wire.output); err != nil {
		return nil, err
	}
	for name, property := range wire.input.Properties {
		if property.IntegerRange && (property.Type != "integer" || property.Minimum == nil || property.Maximum == nil) {
			return nil, fmt.Errorf("invalid integer range for argument %q", name)
		}
	}
	return &wire, nil
}

func (shape wireShape) convert(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	for _, branch := range shape.AnyOf {
		if branch.Type != "null" {
			return branch.convert(value)
		}
	}
	if shape.BigInt {
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("expected a GraphQL BigInt string")
		}
		if _, err := strconv.ParseInt(text, 10, 64); err != nil {
			return nil, err
		}
		return json.Number(text), nil
	}
	if len(shape.EnumWire) != 0 {
		name, _ := value.(string)
		wire, exists := shape.EnumWire[name]
		if !exists {
			return nil, fmt.Errorf("unknown GraphQL enum value")
		}
		return wire, nil
	}
	switch value := value.(type) {
	case map[string]any:
		for key, element := range value {
			field, exists := shape.Properties[key]
			if !exists {
				continue
			}
			if element == nil && field.OmitNull {
				delete(value, key)
				continue
			}
			converted, err := field.convert(element)
			if err != nil {
				return nil, err
			}
			value[key] = converted
		}
	case []any:
		if shape.Items == nil {
			break
		}
		for index, element := range value {
			converted, err := shape.Items.convert(element)
			if err != nil {
				return nil, err
			}
			value[index] = converted
		}
	}
	return value, nil
}

type wireInputError struct {
	field, reason, message string
}

func (failure *wireInputError) Error() string { return failure.message }

func (wire *jsonWire) decodeInput(raw []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("expected an arguments object")
	}
	input := make(map[string]any)
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return nil, errors.New("expected an argument name")
		}
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if failure := wire.validateArgument(name, value); failure != nil {
			return nil, failure
		}
		input[name] = value
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected one arguments object")
	}
	return input, nil
}

func (wire *jsonWire) validateArgument(name string, value any) *wireInputError {
	shape, exists := wire.input.Properties[name]
	if !exists {
		allowed := wire.input.ArgumentOrder
		if len(allowed) == 0 {
			allowed = slices.Sorted(maps.Keys(wire.input.Properties))
		}
		if len(allowed) == 0 {
			return &wireInputError{name, "INVALID_VALUE", fmt.Sprintf("unknown argument %q; this tool takes no arguments", name)}
		}
		return &wireInputError{name, "INVALID_VALUE", fmt.Sprintf("unknown argument %q; allowed arguments: %s", name, strings.Join(allowed, ", "))}
	}
	kind := jsonInputKind(value)
	expected := shape.Type
	if expected == "integer" {
		expected = "number"
	}
	if shape.Format == "date-time" && value != nil {
		const example = "2026-01-31T09:00:00Z"
		if _, err := scalar.DateTime(value); err != nil {
			message := name + " must be an RFC 3339 date-time such as " + example
			return &wireInputError{name, "INVALID_VALUE", message}
		}
	}
	if kind == "null" || expected != "" && kind != expected {
		want := jsonKindWording(shape.Type)
		if want == "" {
			want = "a non-null value"
		}
		return &wireInputError{name, "INVALID_VALUE", fmt.Sprintf("%s must be %s, not %s", name, want, jsonKindWording(kind))}
	}
	if shape.Type == "integer" {
		return shape.validateInteger(name, value.(json.Number))
	}
	if text, ok := value.(string); ok {
		return shape.validateString(name, text)
	}
	return nil
}

func (shape wireShape) validateString(name, value string) *wireInputError {
	if shape.Format == "uuid" {
		if _, err := golem.ParseUUID(value); err != nil {
			return &wireInputError{name, "INVALID_VALUE", name + " must be a UUID such as 3f2a8c1e-9b4d-4e6f-8a70-1c2d3e4f5a6b"}
		}
	}
	if len(shape.Enum) != 0 && !slices.Contains(shape.Enum, value) {
		return &wireInputError{name, "INVALID_VALUE", name + " must be one of: " + strings.Join(shape.Enum, ", ")}
	}
	return nil
}

func jsonKindWording(kind string) string {
	switch kind {
	case "null":
		return "null"
	case "array", "integer", "object":
		return "an " + kind
	case "boolean", "number", "string":
		return "a " + kind
	default:
		return ""
	}
}

func jsonInputKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case json.Number:
		return "number"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}

func (shape wireShape) validateInteger(name string, number json.Number) *wireInputError {
	if strings.ContainsAny(number.String(), ".eE") {
		return &wireInputError{name, "INVALID_VALUE", name + " must be an integer written without a decimal point or exponent"}
	}
	integer, err := number.Int64()
	if err != nil || integer < math.MinInt32 || integer > math.MaxInt32 {
		return &wireInputError{name, "INVALID_VALUE", name + " must be an integer that fits in 32 bits"}
	}
	if shape.IntegerRange {
		minimum, _ := shape.Minimum.Int64()
		maximum, _ := shape.Maximum.Int64()
		if integer < minimum || integer > maximum {
			return &wireInputError{name, "VALUE_RANGE", fmt.Sprintf("%s must be an integer from %d to %d", name, minimum, maximum)}
		}
	}
	return nil
}

func (wire *jsonWire) publicInputFailure(capture *mcpinput.Capture, failure graphql.Error) *sdk.CallToolResult {
	detail := responseErrorDetail(failure)
	if _, declared := wire.input.Properties[detail.Field]; !declared || !capture.Matches(detail) {
		return nil
	}
	return wireFailure(detail.Field, detail.Reason, detail.Message)
}

func responseErrorDetail(failure graphql.Error) mcpinput.Detail {
	code, _ := failure.Extensions["code"].(string)
	field, _ := failure.Extensions["field"].(string)
	reason, _ := failure.Extensions["reason"].(string)
	return mcpinput.Detail{Code: code, Field: field, Reason: reason, Message: failure.Message, Path: failure.Path}
}

func wireFailure(field, reason, message string) *sdk.CallToolResult {
	return publicWireFailure("BAD_USER_INPUT", field, reason, message)
}

func publicWireFailure(code, field, reason, message string) *sdk.CallToolResult {
	detail, _ := json.Marshal(struct {
		Code   string `json:"code"`
		Field  string `json:"field,omitempty"`
		Reason string `json:"reason,omitempty"`
	}{code, field, reason})
	result := toolError(code, message+": "+string(detail))
	result.Meta = nil
	return result
}
