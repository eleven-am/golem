package catalog

import (
	"strings"
	"testing"
)

func TestCatalogDocumentRequiresEveryOutputListBound(t *testing.T) {
	const sdl = `type Query { "Returns a grid of labels." grid(take: Int): [[String!]!]!, "Returns a list of labels." labels: [String!]! }`
	grid := Document{OperationName: "Read", Source: "query Read { cells: grid(take: 1) }"}
	if _, err := CompileDocument(sdl, grid, nil); err != nil {
		t.Fatalf("standalone shape preview should allow unbounded lists: %v", err)
	}
	for _, test := range []struct {
		name       string
		bounds     map[string]int
		dimensions map[string][]int
		missing    string
	}{
		{name: "unknown outer", missing: "data.cells:"},
		{name: "legacy metadata covers only the outer list", bounds: map[string]int{"Query.grid": 10}, missing: "data.cells[]:"},
		{name: "explicit inner bound is required", dimensions: map[string][]int{"Query.grid": {10, 0}}, missing: "data.cells[]:"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := compileCatalogDocument(sdl, grid, test.bounds, test.dimensions)
			if err == nil || !strings.Contains(err.Error(), test.missing) {
				t.Fatalf("missing list bound error = %v, want path %s", err, test.missing)
			}
		})
	}
	tool, err := compileCatalogDocument(sdl, grid, nil, map[string][]int{"Query.grid": {10, 2}})
	if err != nil {
		t.Fatal(err)
	}
	cells := tool.OutputSchema["properties"].(map[string]JSONSchema)["cells"]
	if cells["maxItems"] != 10 || cells["items"].(JSONSchema)["maxItems"] != 2 {
		t.Fatalf("grid schemas = %#v", cells)
	}
	labels := Document{OperationName: "Read", Source: "query Read { labels }"}
	if _, err := compileCatalogDocument(sdl, labels, map[string]int{"Query.labels": 3}, nil); err != nil {
		t.Fatalf("legacy bound for a one-dimensional list: %v", err)
	}
}
