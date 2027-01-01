package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/vektah/gqlparser/v2/ast"
)

func validateReceiptLookups(tools []DocumentCatalogEntry) error {
	byName := make(map[string]DocumentCatalogEntry, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	for _, tool := range tools {
		if tool.ReceiptLookup == nil {
			continue
		}
		lookup := tool.ReceiptLookup
		read, exists := byName[lookup.Tool]
		if !exists || read.Operation != ast.Query || read.Page != nil || read.EmbeddedResourceMIME != "" {
			return fmt.Errorf("MCP tool %q requires a fixed receipt read %q", tool.Name, lookup.Tool)
		}
		properties, _ := read.InputSchema["properties"].(map[string]JSONSchema)
		required, _ := read.InputSchema["required"].([]string)
		if len(required) != 1 || required[0] != lookup.Argument || properties[lookup.Argument]["type"] != "string" {
			return fmt.Errorf("MCP receipt read %q requires exactly one required argument of type string named %q", read.Name, lookup.Argument)
		}
		same, err := sameReceiptShape(tool.OutputSchema, read.OutputSchema)
		if err != nil {
			return fmt.Errorf("compare output for MCP tool %q and its receipt read %q: %w", tool.Name, read.Name, err)
		}
		if tool.JSONWire != read.JSONWire || !same {
			return fmt.Errorf("MCP tool %q and its receipt read %q require the same output shape and JSON wire projection", tool.Name, read.Name)
		}
	}
	return nil
}

func sameReceiptShape(write, read JSONSchema) (bool, error) {
	writeShape, err := receiptShape(write)
	if err != nil {
		return false, err
	}
	readShape, err := receiptShape(read)
	return reflect.DeepEqual(writeShape, readShape), err
}

func receiptShape(shape JSONSchema) (map[string]any, error) {
	data, err := json.Marshal(shape)
	if err != nil {
		return nil, err
	}
	var decoded map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	return validationShape(decoded), nil
}
