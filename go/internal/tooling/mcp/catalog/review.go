package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
)

// Filename names the reviewed generated catalog beside the application schema.
const Filename = "zz_golem_mcp.catalog.json"

// Change reports newly reachable capabilities of one tool.
type Change struct {
	Tool             string   `json:"tool"`
	Added            bool     `json:"added,omitempty"`
	Removed          bool     `json:"removed,omitempty"`
	MetadataChanged  bool     `json:"metadataChanged,omitempty"`
	OperationChanged bool     `json:"operationChanged,omitempty"`
	AddedInputs      []string `json:"addedInputs,omitempty"`
	AddedOutputs     []string `json:"addedOutputs,omitempty"`
	AddedWritable    []string `json:"addedWritable,omitempty"`
	RemovedInputs    []string `json:"removedInputs,omitempty"`
	RemovedOutputs   []string `json:"removedOutputs,omitempty"`
	RemovedWritable  []string `json:"removedWritable,omitempty"`
	InputChanged     bool     `json:"inputValidationChanged,omitempty"`
	OutputChanged    bool     `json:"outputValidationChanged,omitempty"`

	EmbeddedResourceChanged bool `json:"embeddedResourceChanged,omitempty"`
	PublicErrorsChanged     bool `json:"publicErrorsChanged,omitempty"`
	ReceiptLookupChanged    bool `json:"receiptLookupChanged,omitempty"`
	JSONWireChanged         bool `json:"jsonWireChanged,omitempty"`
	ReadComplexityChanged   bool `json:"readComplexityChanged,omitempty"`
}

// RequiresAcceptance identifies new tools, effects, or reachable paths.
func (change Change) RequiresAcceptance() bool {
	return change.Added || change.OperationChanged || change.InputChanged || change.OutputChanged || change.ReadComplexityChanged || change.JSONWireChanged || change.PublicErrorsChanged || change.EmbeddedResourceChanged || change.ReceiptLookupChanged || len(change.AddedInputs)+len(change.AddedOutputs)+len(change.AddedWritable) > 0
}

// Compare returns a deterministic diff of catalog metadata and reachable paths.
func Compare(previous, prospective []byte) ([]Change, error) {
	before, err := catalogTools(previous, true)
	if err != nil {
		return nil, fmt.Errorf("read previous MCP catalog: %w", err)
	}
	after, err := catalogTools(prospective, false)
	if err != nil {
		return nil, fmt.Errorf("read prospective MCP catalog: %w", err)
	}
	var changes []Change
	for name, next := range after {
		old, exists := before[name]
		oldInputs, inputs := schemaPaths(old.InputSchema), schemaPaths(next.InputSchema)
		oldOutputs, outputs := schemaPaths(old.OutputSchema), schemaPaths(next.OutputSchema)
		oldWritable, writable := fieldSet(old.WritableFields), fieldSet(next.WritableFields)
		change := Change{
			Tool: name, Added: !exists,
			MetadataChanged:  exists && !reflect.DeepEqual(old.ToolMetadata, next.ToolMetadata),
			OperationChanged: exists && (old.Operation != next.Operation || old.OperationDigest != next.OperationDigest),
			AddedInputs:      addedPaths(oldInputs, inputs),
			AddedOutputs:     addedPaths(oldOutputs, outputs),
			AddedWritable:    addedPaths(oldWritable, writable),
			RemovedInputs:    addedPaths(inputs, oldInputs),
			RemovedOutputs:   addedPaths(outputs, oldOutputs),
			RemovedWritable:  addedPaths(writable, oldWritable),
			InputChanged:     exists && !reflect.DeepEqual(validationShape(old.InputSchema), validationShape(next.InputSchema)),
			OutputChanged:    exists && !reflect.DeepEqual(validationShape(old.OutputSchema), validationShape(next.OutputSchema)),

			EmbeddedResourceChanged: exists && old.EmbeddedResourceMIME != next.EmbeddedResourceMIME,
			PublicErrorsChanged:     exists && !reflect.DeepEqual(old.PublicErrors, next.PublicErrors),
			ReceiptLookupChanged:    exists && !reflect.DeepEqual(old.ReceiptLookup, next.ReceiptLookup),
			JSONWireChanged:         exists && old.JSONWire != next.JSONWire,
			ReadComplexityChanged:   exists && old.ReadComplexity != next.ReadComplexity,
		}
		if change.RequiresAcceptance() || change.MetadataChanged || len(change.RemovedInputs)+len(change.RemovedOutputs)+len(change.RemovedWritable) > 0 {
			changes = append(changes, change)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			changes = append(changes, Change{Tool: name, Removed: true})
		}
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Tool, b.Tool) })
	return changes, nil
}

func catalogTools(source []byte, allowV1 bool) (map[string]DocumentCatalogEntry, error) {
	tools := make(map[string]DocumentCatalogEntry)
	if source == nil {
		return tools, nil
	}
	var decoded DocumentCatalog
	decoder := json.NewDecoder(bytes.NewReader(source))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	validVersion := decoded.FormatVersion == DocumentCatalogFormatVersion || allowV1 && decoded.FormatVersion == 1
	if decoder.Decode(new(any)) != io.EOF || !validVersion || decoded.Tools == nil {
		return nil, fmt.Errorf("invalid or unsupported MCP catalog")
	}
	for _, entry := range decoded.Tools {
		if _, exists := tools[entry.Name]; exists || entry.Name == "" {
			return nil, fmt.Errorf("duplicate or empty MCP tool name")
		}
		tools[entry.Name] = entry
	}
	return tools, nil
}

func schemaPaths(schema JSONSchema) map[string]bool {
	paths := make(map[string]bool)
	definitions, _ := schema["$defs"].(map[string]any)
	collectPaths(schema, "", definitions, paths, make(map[string]bool))
	return paths
}

func collectPaths(schema map[string]any, prefix string, definitions map[string]any, paths, visiting map[string]bool) {
	props, _ := schema["properties"].(map[string]any)
	for name, member := range props {
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		paths[path] = true
		child, _ := member.(map[string]any)
		collectPaths(child, path, definitions, paths, visiting)
	}
	if items, ok := schema["items"].(map[string]any); ok {
		collectPaths(items, prefix+"[]", definitions, paths, visiting)
	}
	for _, kind := range []string{"anyOf", "allOf", "oneOf"} {
		alternatives, _ := schema[kind].([]any)
		for _, alternative := range alternatives {
			child, _ := alternative.(map[string]any)
			collectPaths(child, prefix, definitions, paths, visiting)
		}
	}
	ref, _ := schema["$ref"].(string)
	if name, local := strings.CutPrefix(ref, "#/$defs/"); local && !visiting[name] {
		visiting[name] = true
		child, _ := definitions[name].(map[string]any)
		collectPaths(child, prefix, definitions, paths, visiting)
		delete(visiting, name)
	}
}

func fieldSet(fields []string) map[string]bool {
	paths := make(map[string]bool, len(fields))
	for _, field := range fields {
		paths[field] = true
	}
	return paths
}

func addedPaths(previous, prospective map[string]bool) []string {
	var added []string
	for path := range prospective {
		if !previous[path] {
			added = append(added, path)
		}
	}
	slices.Sort(added)
	return added
}

func validationShape(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	shape := make(map[string]any, len(schema))
	for key, value := range schema {
		switch key {
		case "description", "title", "$comment", "examples":
			continue
		case "properties", "$defs":
			children, _ := value.(map[string]any)
			normalized := make(map[string]any, len(children))
			for name, child := range children {
				normalized[name] = validationNode(child)
			}
			value = normalized
		case "items":
			value = validationNode(value)
		case "anyOf", "allOf", "oneOf":
			children, _ := value.([]any)
			normalized := make([]any, len(children))
			for index, child := range children {
				normalized[index] = validationNode(child)
			}
			value = normalized
		}
		shape[key] = value
	}
	return shape
}

func validationNode(value any) any {
	if schema, ok := value.(map[string]any); ok {
		return validationShape(schema)
	}
	return value
}
