package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFixedJSONWireCatalogUsesOptionalNativeFields(t *testing.T) {
	const sdl = `
		scalar BigInt
		enum State { READY HELD }
		type Result { state: State!, sequence: BigInt, slots: [BigInt]! }
		type Query { result(take: Int, read: Boolean, state: State): Result! }
	`
	const operation = "query Search($take: Int, $read: Boolean, $state: State) { result(take: $take, read: $read, state: $state) { state sequence slots } }"
	document := Document{
		SourceName: "search.graphql", Source: operation, OperationName: "Search", FlatResponse: true, JSONWire: true,
		IntegerRanges:  map[string]IntegerRange{"take": {Minimum: 1, Maximum: 100}},
		EnumWireValues: map[string][]EnumWireValue{"State": {{Name: "HELD", Value: "held"}, {Name: "READY", Value: "ready"}}},
	}
	compiled, err := CompileDocument(sdl, document, nil)
	if err != nil {
		t.Fatal(err)
	}
	output := compiled.OutputSchema["properties"].(map[string]JSONSchema)
	requireKeys(t, decodeSchema(t, compiled.OutputSchema), "slots", "state")
	if sequence := output["sequence"]; sequence["type"] != "integer" || sequence["x-golem-omit-null"] != true {
		t.Fatalf("sequence = %#v", sequence)
	}
	if got, _ := json.Marshal(output["state"]["enum"]); string(got) != `["held","ready"]` {
		t.Fatalf("enum = %s", got)
	}
	slots := output["slots"]["items"].(JSONSchema)
	if slots["anyOf"].([]JSONSchema)[1]["type"] != "null" {
		t.Fatalf("list item shape = %#v", slots)
	}
	input := compiled.InputSchema["properties"].(map[string]JSONSchema)
	if got, _ := json.Marshal(input["state"]["enum"]); string(got) != `["HELD","READY"]` {
		t.Fatalf("input enum = %s", got)
	}
	if compiled.InputSchema["required"] != nil || input["read"]["type"] != "boolean" ||
		input["take"]["minimum"] != int32(1) || input["take"]["maximum"] != int32(100) {
		t.Fatalf("input = %#v", compiled.InputSchema)
	}
	document.IntegerRanges["unknown"] = IntegerRange{Minimum: 1, Maximum: 2}
	if _, err := CompileDocument(sdl, document, nil); err == nil || !strings.Contains(err.Error(), "unknown variable $unknown") {
		t.Fatalf("unknown range = %v", err)
	}
}
