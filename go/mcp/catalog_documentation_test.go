package mcp

import (
	"encoding/json"
	"testing"
)

func TestCatalogEnumChoiceDescriptionsUseSupportedSchemaKeywords(t *testing.T) {
	const source = `{
	  "formatVersion": 2,
	  "tools": [{
	    "name": "read_state",
 "title": "Read State",
 "annotations": {"readOnlyHint":true,"destructiveHint":false,"idempotentHint":true,"openWorldHint":false},
	    "description": "Returns the requested review state.",
	    "operation": "query",
	    "operationDigest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	    "inputSchema": {"type": "object", "properties": {"value": {
	      "type": "string", "enum": ["PUBLISHED", "DRAFT"], "default": "DRAFT",
	      "oneOf": [
	        {"const": "PUBLISHED", "description": "Available to readers."},
	        {"const": "DRAFT", "description": "Waiting for review."}
	      ]
	    }}},
	    "outputSchema": {"type": "object", "properties": {"state": {"anyOf": [
	      {"type": "string", "enum": ["PUBLISHED", "DRAFT"], "oneOf": [
	        {"const": "PUBLISHED", "description": "Available to readers."},
	        {"const": "DRAFT", "description": "Waiting for review."}
	      ]},
	      {"type": "null"}
	    ]}}}
	  }]
	}`
	tools, err := readCatalog([]byte(source), nil)
	if err != nil {
		t.Fatalf("locked JSON Schema library rejected documented enum choices: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("expected one tool, got %d", len(tools))
	}
	for _, request := range []json.RawMessage{json.RawMessage(`{}`), json.RawMessage(`{"value":"PUBLISHED"}`), json.RawMessage(`{"value":"DRAFT"}`)} {
		if _, err := toolInput(tools[0], request); err != nil {
			t.Errorf("valid input %s rejected: %v", request, err)
		}
	}
	if _, err := toolInput(tools[0], json.RawMessage(`{"value":"DELETED"}`)); err == nil {
		t.Error("accepted a value outside the GraphQL enum")
	}
	if err := tools[0].output.Validate(map[string]any{"state": nil}); err != nil {
		t.Errorf("nullable enum output rejected: %v", err)
	}
}
