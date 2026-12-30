package catalog

import (
	"encoding/json"
	"testing"
)

func TestGeneratedPageCatalogProjectsWireSchemas(t *testing.T) {
	const sdl = `"Identifies a stored item by key."
input ItemKey { "The unique item identifier." id: ID }
"A row in the item catalog."
type Item { "The unique item identifier." id: ID! }
type Query { "List items." items("Starts at this unique selector." cursor: ItemKey, "Skips matching items." skip: Int, "Limits the result count." take: Int): [Item!]! }`
	source := ToolSource{
		Document: Document{Metadata: fixtureToolMetadata("List items", true), SourceName: "generated list", OperationName: "list_items", Source: `query list_items($cursor: ItemKey, $skip: Int, $take: Int! = 10) {
			items(cursor: $cursor, skip: $skip, take: $take) { id }
		}`},
		SDL: sdl, ListBounds: map[string]int{"Query.items": 10}, MaxItems: 10, Private: true,
		Page: &Page{Root: "items", Fields: []PageField{{Output: "id", Input: "id"}}, Default: 8, Maximum: 9},
	}
	artifact, err := BuildToolCatalog([]ToolSource{source})
	if err != nil {
		t.Fatal(err)
	}
	var published DocumentCatalog
	if err := json.Unmarshal(artifact.Published, &published); err != nil {
		t.Fatal(err)
	}
	entry := published.Tools[0]
	if entry.Page == nil || entry.Page.Maximum != 9 || artifact.Executables[0].Page == nil || artifact.Executables[0].MaxItems != 10 {
		t.Fatalf("page publication = %#v, executables = %#v", entry.Page, artifact.Executables)
	}
	input := entry.InputSchema["properties"].(map[string]any)
	if _, exists := input["skip"]; exists {
		t.Fatal("published input exposes internal skip")
	}
	cursor := input["cursor"].(map[string]any)["anyOf"].([]any)
	if cursor[0].(map[string]any)["type"] != "string" || cursor[1].(map[string]any)["type"] != "null" {
		t.Fatalf("cursor schema = %#v", cursor)
	}
	take := input["take"].(map[string]any)
	if take["maximum"] != float64(9) || take["default"] != float64(8) {
		t.Fatalf("take schema = %#v", take)
	}
	page := entry.OutputSchema["properties"].(map[string]any)["items"].(map[string]any)
	fields := page["properties"].(map[string]any)
	rows := fields["rows"].(map[string]any)
	next := fields["next"].(map[string]any)["anyOf"].([]any)
	if page["type"] != "object" || rows["maxItems"] != float64(9) || next[0].(map[string]any)["type"] != "string" ||
		next[1].(map[string]any)["type"] != "null" {
		t.Fatalf("page schema = %#v", page)
	}
}
