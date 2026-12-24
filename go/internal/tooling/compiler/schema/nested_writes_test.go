package schema

import (
	"context"
	"testing"
)

func TestExtractRejectsMisplacedNestedWriteDeclarations(t *testing.T) {
	result := Extract(context.Background(), Config{Dir: "testdata/nestedconflict", Pattern: "."})
	counts := map[string]int{}
	for _, diagnostic := range result.Diagnostics {
		counts[diagnostic.Code]++
	}
	want := map[string]int{
		"P1_GOLEM_TAG_NESTED_SCALAR":        1,
		"P1_GOLEM_TAG_NESTED_VALUE":         1,
		"P1_GOLEM_TAG_NESTED_MODE_CONFLICT": 2,
		"P5_SCHEMA_NESTED_WRITES_LEVEL":     1,
		"P5_SCHEMA_NESTED_WRITES_DUPLICATE": 1,
	}
	for code, count := range want {
		if counts[code] != count {
			t.Fatalf("%s reported %d times, want %d; diagnostics = %#v", code, counts[code], count, result.Diagnostics)
		}
	}
}
