package catalog

import (
	"strings"
	"testing"
)

func TestCatalogReviewRequiresAcceptanceForExistingSchemaBounds(t *testing.T) {
	previous := `{"formatVersion":2,"tools":[{"name":"get_item","operation":"query","operationDigest":"unchanged","inputSchema":{"properties":{"state":{"oneOf":[{"const":"NOW","description":"Listed now."}]}}},"outputSchema":{"properties":{"rows":{"type":"array","maxItems":4,"items":{"type":"string"}}}}}]}`
	for _, scenario := range []struct {
		name, from, to string
	}{
		{"new enum choice", `"Listed now."}`, `"Listed now."},{"const":"LATER","description":"Listed later."}`},
		{"increased list bound", `"maxItems":4`, `"maxItems":8`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			next := strings.Replace(previous, scenario.from, scenario.to, 1)
			changes, err := Compare([]byte(previous), []byte(next))
			if err != nil || len(changes) != 1 || !changes[0].RequiresAcceptance() {
				t.Fatalf("widened schema review = %+v, %v", changes, err)
			}
		})
	}
	changedProse := strings.Replace(previous, "Listed now.", "Available immediately.", 1)
	if changes, err := Compare([]byte(previous), []byte(changedProse)); err != nil || len(changes) != 0 {
		t.Fatalf("enum prose changed the validation contract = %+v, %v", changes, err)
	}
}

func TestCatalogReviewReportsRemovedOutputsApartFromFixedDocumentChanges(t *testing.T) {
	before := `{"formatVersion":1,"tools":[{"name":"get_item","operation":"query","operationDigest":"before","outputSchema":{"properties":{"id":{"type":"string"},"title":{"type":"string"}}}}]}`
	after := `{"formatVersion":2,"tools":[{"name":"get_item","operation":"query","operationDigest":"after","outputSchema":{"properties":{"id":{"type":"string"}}}}]}`
	changes, err := Compare([]byte(before), []byte(after))
	if err != nil || len(changes) != 1 || !changes[0].OperationChanged ||
		len(changes[0].RemovedOutputs) != 1 || changes[0].RemovedOutputs[0] != "title" {
		t.Fatalf("narrowed fixed document review = %+v, %v", changes, err)
	}
}

func TestCatalogReviewReportsAuthoredMetadataWithoutCapabilityAcceptance(t *testing.T) {
	v1 := `{"formatVersion":1,"tools":[{"name":"get_item","operation":"query","operationDigest":"unchanged"}]}`
	v2 := `{"formatVersion":2,"tools":[{"name":"get_item","operation":"query","operationDigest":"unchanged","title":"Get Item","annotations":{"readOnlyHint":true,"destructiveHint":false,"idempotentHint":true,"openWorldHint":false}}]}`
	for _, before := range []string{v1, strings.Replace(v2, "Get Item", "Fetch Item", 1), strings.Replace(v2, `"openWorldHint":false`, `"openWorldHint":true`, 1)} {
		changes, err := Compare([]byte(before), []byte(v2))
		if err != nil || len(changes) != 1 || !changes[0].MetadataChanged || changes[0].RequiresAcceptance() {
			t.Fatalf("metadata review = %+v, %v", changes, err)
		}
	}
}

func TestCatalogReviewRequiresAcceptanceForFixedReadBudget(t *testing.T) {
	const before = `{"formatVersion":2,"tools":[{"name":"search","operation":"query","operationDigest":"unchanged"}]}`
	const after = `{"formatVersion":2,"tools":[{"name":"search","operation":"query","operationDigest":"unchanged","readComplexity":4000000}]}`
	for _, pair := range [][2]string{{before, after}, {after, before}} {
		changes, err := Compare([]byte(pair[0]), []byte(pair[1]))
		if err != nil || len(changes) != 1 || !changes[0].ReadComplexityChanged ||
			!changes[0].RequiresAcceptance() || changes[0].OperationChanged {
			t.Fatalf("changed read budget review = %+v, %v", changes, err)
		}
	}
}

func TestDocumentRejectsFixedReadBudgetOnMutation(t *testing.T) {
	const sdl = "type Query { status: String } type Mutation { reset: Boolean! }"
	_, err := CompileDocument(sdl, Document{
		SourceName: "reset.graphql", Source: "mutation Reset { reset }",
		OperationName: "Reset", ReadComplexity: 100_001,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "a fixed read complexity requires a query") {
		t.Fatalf("compile error = %v", err)
	}
}
