package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"github.com/eleven-am/golem/go/graphql"
	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func toolInput(tool compiledTool, raw json.RawMessage) (map[string]any, error) {
	input := map[string]any{}
	if len(raw) != 0 {
		if tool.jsonWire != nil {
			var err error
			input, err = tool.jsonWire.decodeInput(raw)
			if err != nil {
				return nil, err
			}
		} else if err := exactJSON(raw, &input); err != nil || input == nil {
			return nil, errors.New("expected an arguments object")
		}
	}
	return input, validateJSONValue(tool.input, input)
}

func toolOutput(tool compiledTool, response graphql.Response, maxBytes int) *sdk.CallToolResult {
	encoded, err := json.Marshal(response.Data)
	if err != nil || len(encoded) > maxBytes {
		return nil
	}
	var output any
	if err := exactJSON(encoded, &output); err != nil {
		return nil
	}
	if tool.jsonWire != nil {
		output, err = tool.jsonWire.output.convert(output)
		if err != nil {
			return nil
		}
		encoded, err = json.Marshal(output)
		if err != nil || len(encoded) > maxBytes {
			return nil
		}
	}
	if validateJSONValue(tool.output, output) != nil {
		return nil
	}
	return &sdk.CallToolResult{
		StructuredContent: json.RawMessage(encoded),
		Content:           []sdk.Content{&sdk.TextContent{Text: string(encoded)}},
	}
}

func exactJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func validateJSONValue(schema *jsonschema.Resolved, value any) error {
	normalized, err := validationValue(value)
	if err != nil {
		return err
	}
	return schema.Validate(normalized)
}

func validationValue(value any) (any, error) {
	switch value := value.(type) {
	case json.Number:
		if number, err := value.Int64(); err == nil {
			return number, nil
		}
		if number, err := strconv.ParseUint(value.String(), 10, 64); err == nil {
			return number, nil
		}
		return value.Float64()
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, element := range value {
			normalized, err := validationValue(element)
			if err != nil {
				return nil, err
			}
			result[key] = normalized
		}
		return result, nil
	case []any:
		result := make([]any, len(value))
		for index, element := range value {
			normalized, err := validationValue(element)
			if err != nil {
				return nil, err
			}
			result[index] = normalized
		}
		return result, nil
	default:
		return value, nil
	}
}
