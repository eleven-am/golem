package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/eleven-am/golem/go/graphql"
)

func TestGeneratedListCursorErrorReachesMCP(t *testing.T) {
	backend := &testBackend{run: func(context.Context, string, string, map[string]any) graphql.Response {
		return graphql.Response{Errors: []graphql.Error{{
			Message:    "The list continuation is invalid. Restart from the first page.",
			Extensions: map[string]any{"code": "CURSOR_INVALID"},
		}}}
	}}
	config := testConfig(backend)
	config.Eligible = func(context.Context, string, Tool) bool { return true }
	tools, err := readCatalog(backend.MCPCatalog(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.write {
			continue
		}
		result := executeRead(t.Context(), config, "reader", tool, json.RawMessage(`{"id":7}`))
		if !result.IsError || result.Meta["golem"].(map[string]string)["code"] != "CURSOR_INVALID" {
			t.Fatalf("MCP cursor failure = %+v", result)
		}
		return
	}
	t.Fatal("test catalog contains no read")
}
