package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/eleven-am/golem/go/graphql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFixedJSONWireProducesExactContentAndInputErrors(t *testing.T) {
	const input = `{"type":"object","properties":{
		"take":{"type":"integer","minimum":1,"maximum":100,"x-golem-integer-range":true},
		"read":{"type":"boolean"},"accountId":{"type":"string","format":"uuid"},
		"dateFrom":{"type":"string","format":"date-time"}
	},"x-golem-argument-order":["take","read","accountId","dateFrom"],"additionalProperties":false}`
	const output = `{"type":"object","properties":{
		"state":{"type":"string","enum":["ready"],"x-golem-enum-wire":{"READY":"ready"}},
		"seq":{"type":"integer","x-golem-bigint":true},
		"optional":{"type":"string","x-golem-omit-null":true},
		"opaque":{"type":"object"}
	},"required":["state","seq"],"additionalProperties":false}`
	wire, err := compileJSONWire(json.RawMessage(input), json.RawMessage(output))
	if err != nil {
		t.Fatal(err)
	}
	inputValidator, err := resolveSchema(json.RawMessage(input), true)
	if err != nil {
		t.Fatal(err)
	}
	outputValidator, err := resolveSchema(json.RawMessage(output), false)
	if err != nil {
		t.Fatal(err)
	}
	tool := compiledTool{
		jsonWire: wire, input: inputValidator, output: outputValidator,
		metadata: Tool{Name: "read_note"},
	}
	data := map[string]any{
		"state": "READY", "seq": "9223372036854775807", "optional": nil,
		"opaque": map[string]any{"leaveNull": nil},
	}
	const want = `{"opaque":{"leaveNull":null},"seq":9223372036854775807,"state":"ready"}`
	got := toolOutput(tool, graphql.Response{Data: data}, 1024)
	if got == nil || string(got.StructuredContent.(json.RawMessage)) != want || got.Content[0].(*sdk.TextContent).Text != want {
		t.Fatalf("response = %+v, want %s", got, want)
	}
	if data["seq"] != "9223372036854775807" {
		t.Fatalf("backend result was mutated: %v", data)
	}
	backend := &testBackend{}
	for _, test := range []struct{ arguments, message string }{
		{`{"read":null}`, `read must be a boolean, not null: {"code":"BAD_USER_INPUT","field":"read","reason":"INVALID_VALUE"}`},
		{`{"read":null,"read":true}`, `read must be a boolean, not null: {"code":"BAD_USER_INPUT","field":"read","reason":"INVALID_VALUE"}`},
		{`{"read":null,"accountId":"not-a-uuid"}`, `read must be a boolean, not null: {"code":"BAD_USER_INPUT","field":"read","reason":"INVALID_VALUE"}`},
		{`{"limit":1}`, `unknown argument "limit"; allowed arguments: take, read, accountId, dateFrom: {"code":"BAD_USER_INPUT","field":"limit","reason":"INVALID_VALUE"}`},
		{`{"dateFrom":5}`, `dateFrom must be an RFC 3339 date-time such as 2026-01-31T09:00:00Z: {"code":"BAD_USER_INPUT","field":"dateFrom","reason":"INVALID_VALUE"}`},
		{`{"dateFrom":"yesterday"}`, `dateFrom must be an RFC 3339 date-time such as 2026-01-31T09:00:00Z: {"code":"BAD_USER_INPUT","field":"dateFrom","reason":"INVALID_VALUE"}`},
		{`{"take":101}`, `take must be an integer from 1 to 100: {"code":"BAD_USER_INPUT","field":"take","reason":"VALUE_RANGE"}`},
		{`{"accountId":"not-a-uuid"}`, `accountId must be a UUID such as 3f2a8c1e-9b4d-4e6f-8a70-1c2d3e4f5a6b: {"code":"BAD_USER_INPUT","field":"accountId","reason":"INVALID_VALUE"}`},
	} {
		result := executeRead(t.Context(), testConfig(backend), "reader", tool, json.RawMessage(test.arguments))
		if !result.IsError || result.StructuredContent != nil || result.Content[0].(*sdk.TextContent).Text != test.message {
			t.Fatalf("%s = %+v, want %s", test.arguments, result, test.message)
		}
	}
	if got := backend.calls.Load(); got != 0 {
		t.Fatalf("%d invalid calls reached the backend", got)
	}
	backend.run = func(context.Context, string, string, map[string]any) graphql.Response {
		return graphql.Response{Errors: []graphql.Error{{
			Message: "private application detail", Extensions: map[string]any{"code": "BAD_USER_INPUT", "field": "private field"},
		}}}
	}
	refused := executeRead(t.Context(), testConfig(backend), "reader", tool, json.RawMessage(`{}`))
	if !refused.IsError || refused.Content[0].(*sdk.TextContent).Text != "MCP tool execution failed" {
		t.Fatalf("backend error = %+v", refused)
	}
}
