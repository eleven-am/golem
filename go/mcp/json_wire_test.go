package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/eleven-am/golem/go/golem"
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
		{`{"dateFrom":null}`, `dateFrom must be a string, not null: {"code":"BAD_USER_INPUT","field":"dateFrom","reason":"INVALID_VALUE"}`},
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
			Message: "private application detail", Extensions: map[string]any{"code": "BAD_USER_INPUT", "field": "take", "reason": "INVALID_VALUE"},
		}}}
	}
	refused := executeRead(t.Context(), testConfig(backend), "reader", tool, json.RawMessage(`{}`))
	if !refused.IsError || refused.Content[0].(*sdk.TextContent).Text != "MCP tool execution failed" {
		t.Fatalf("backend error = %+v", refused)
	}
}

func TestFixedJSONWireOnlyPresentsCapturedInputErrors(t *testing.T) {
	const input = `{"type":"object","properties":{"name":{"type":"string"}}}`
	const output = `{"type":"object"}`
	wire, err := compileJSONWire(json.RawMessage(input), json.RawMessage(output))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := resolveSchema(json.RawMessage(input), true)
	if err != nil {
		t.Fatal(err)
	}
	tool := compiledTool{jsonWire: wire, input: schema, metadata: Tool{Name: "read_note"}}
	for _, test := range []struct {
		name      string
		field     string
		count     int
		alterPath bool
		want      string
	}{
		{name: "known field", field: "name", count: 1, want: `name must not be blank: {"code":"BAD_USER_INPUT","field":"name","reason":"INVALID_VALUE"}`},
		{name: "unknown field", field: "internal", count: 1, want: "MCP tool execution failed"},
		{name: "changed path", field: "name", count: 1, alterPath: true, want: "MCP tool execution failed"},
		{name: "ambiguous concurrent failures", field: "name", count: 2, want: "MCP tool execution failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &testBackend{run: func(ctx context.Context, _, _ string, _ map[string]any) graphql.Response {
				cause := errors.New("private detail")
				failure := golem.InputError(golem.ReasonInvalidValue, "read", test.field, "name must not be blank", cause)
				path := []any{"read"}
				var workers sync.WaitGroup
				results := make([]graphql.Error, test.count)
				for index := range results {
					workers.Go(func() { results[index] = graphql.PresentError(ctx, failure, path, nil) })
				}
				workers.Wait()
				if test.alterPath {
					results[0].Path = []any{"other"}
				}
				return graphql.Response{Errors: results[:1]}
			}}
			result := executeRead(t.Context(), testConfig(backend), "reader", tool, json.RawMessage(`{}`))
			if !result.IsError || result.StructuredContent != nil || result.Content[0].(*sdk.TextContent).Text != test.want {
				t.Fatalf("failure = %+v, want %s", result, test.want)
			}
		})
	}
}
