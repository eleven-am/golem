package catalog

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const documentSDL = `
directive @oneOf on INPUT_OBJECT
scalar BigInt
scalar Decimal
scalar UUID
enum State { READY HELD }
input Selector @oneOf { id: UUID, number: BigInt }
input Filter { state: State = READY, parent: Filter }
type Note { id: UUID!, amount: Decimal, number: BigInt!, state: State! }
type Query { notes("Selects a note by its stable key." key: Selector!, filter: Filter, take: Int!): [Note!]! }
type Mutation { mark(key: Selector!): Note }
type Subscription { changed: Note }
`

func TestCompileDocumentDerivesInputAndOutputSchemas(t *testing.T) {
	tool, err := CompileDocument(documentSDL, Document{
		SourceName:    "tools/notes.graphql",
		OperationName: "ReadNotes",
		Source: `
# Read notes using a stable key.
query ReadNotes($key: Selector!, $filter: Filter = null, $take: Int! = 2, $show: Boolean!) {
  results: notes(key: $key, filter: $filter, take: $take) {
    ...Core
    value: amount @include(if: $show)
    ... on Note { number }
  }
}
fragment Core on Note { id state }
`,
	}, map[string]int{"Query.notes": 10})
	if err != nil {
		t.Fatal(err)
	}
	if tool.OperationName != "ReadNotes" || tool.Operation != "query" {
		t.Fatalf("operation = %s %s", tool.Operation, tool.OperationName)
	}
	if tool.Description != "Read notes using a stable key." {
		t.Errorf("tool description = %q", tool.Description)
	}
	input := decodeSchema(t, tool.InputSchema)
	requireKeys(t, input, "key", "show")
	variables := schemaObject(t, input["properties"])
	if got := schemaObject(t, variables["key"])["description"]; got != "Selects a note by its stable key." {
		t.Errorf("key description = %v", got)
	}
	if got := schemaObject(t, variables["take"])["default"]; got != float64(2) {
		t.Errorf("take default = %v, want 2", got)
	}
	filterVariable := schemaObject(t, variables["filter"])
	if value, ok := filterVariable["default"]; !ok || value != nil {
		t.Errorf("filter default = %v, present=%t, want explicit null", value, ok)
	}
	definitions := schemaObject(t, input["$defs"])
	selector := schemaObject(t, definitions["Selector"])
	if selector["minProperties"] != float64(1) || selector["maxProperties"] != float64(1) {
		t.Errorf("selector must accept exactly one property, got %v", selector)
	}
	selectorFields := schemaObject(t, selector["properties"])
	if number := schemaObject(t, selectorFields["number"]); number["type"] != "string" || number["anyOf"] != nil {
		t.Errorf("one-of BigInt field = %v, want non-null string", number)
	}
	filter := schemaObject(t, definitions["Filter"])
	filterFields := schemaObject(t, filter["properties"])
	if state := schemaObject(t, filterFields["state"]); state["default"] != "READY" || state["anyOf"] == nil {
		t.Errorf("state = %v, want nullable enum with READY default", state)
	}
	parentChoices := schemaObject(t, filterFields["parent"])["anyOf"].([]any)
	if reference := schemaObject(t, parentChoices[0])["$ref"]; reference != "#/$defs/Filter" {
		t.Errorf("parent reference = %v, want recursive Filter", reference)
	}

	output := decodeSchema(t, tool.OutputSchema)
	requireKeys(t, output, "results")
	results := schemaObject(t, schemaObject(t, output["properties"])["results"])
	if results["maxItems"] != float64(10) {
		t.Errorf("results list bound = %v", results["maxItems"])
	}
	note := schemaObject(t, results["items"])
	requireKeys(t, note, "id", "number", "state")
	fields := schemaObject(t, note["properties"])
	if decimal := schemaObject(t, fields["value"]); decimal["anyOf"] == nil || fields["amount"] != nil {
		t.Errorf("decimal alias did not preserve nullable shape: %v", fields)
	}
	if number := schemaObject(t, fields["number"]); number["type"] != "string" {
		t.Errorf("BigInt output = %v, want precision-preserving string", number)
	}
}

func TestCompileDocumentRejectsInvalidOrUnsupportedOperations(t *testing.T) {
	for _, test := range []struct {
		name, source, errorText string
	}{
		{"", "{ __typename }", "named operation"},
		{"Other", "query Read { __typename }", "no operation named"},
		{"Read", "query Read { hidden { id } }", "Cannot query field"},
		{"Read", "query Read { secret: __schema { queryType { name } } }", "introspection is unsupported"},
		{"Read", "query Read { ...Probe @skip(if: true) } fragment Probe on Query { __schema { queryType { name } } }", "introspection is unsupported"},
		{"Read", "subscription Read { changed { id } }", "subscription is unsupported"},
		{"Read", "query Read { ...Loop } fragment Loop on Query { ...Loop }", "Cannot spread fragment"},
	} {
		_, err := CompileDocument(documentSDL, Document{SourceName: "tools/check.graphql", Source: test.source, OperationName: test.name}, nil)
		if err == nil || !strings.Contains(err.Error(), test.errorText) {
			t.Errorf("%s: got %v, want %q", test.source, err, test.errorText)
		}
	}
}

func TestCompileDocumentMergesSelectionsAndProducesDeterministicSchemas(t *testing.T) {
	first := `mutation Mark($key: Selector!) { updated: mark(key: $key) { id } updated: mark(key: $key) { amount } }`
	second := `mutation Mark($key: Selector!) { updated: mark(key: $key) { amount id } }`
	var outputs []JSONSchema
	for _, source := range []string{first, second} {
		tool, err := CompileDocument(documentSDL, Document{SourceName: "tools/mark.graphql", Source: source, OperationName: "Mark"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tool.Operation != "mutation" {
			t.Fatalf("operation = %s, want mutation", tool.Operation)
		}
		outputs = append(outputs, tool.OutputSchema)
	}
	if !reflect.DeepEqual(outputs[0], outputs[1]) {
		t.Fatalf("equivalent selections produced different schemas: %v, %v", outputs[0], outputs[1])
	}
}

func decodeSchema(t *testing.T, schema JSONSchema) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func schemaObject(t *testing.T, value any) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected schema object, got %v", value)
	}
	return result
}

func requireKeys(t *testing.T, schema map[string]any, keys ...any) {
	t.Helper()
	if !reflect.DeepEqual(schema["required"], keys) {
		t.Errorf("required = %v, want %v", schema["required"], keys)
	}
}
