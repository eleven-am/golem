package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/graphql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHermesSemanticProviderUnavailableWire(t *testing.T) {
	const code = "EMBEDDING_UNAVAILABLE"
	const generic = "MCP tool execution failed"
	const public = `embedding provider is unavailable: {"code":"EMBEDDING_UNAVAILABLE"}`
	for _, test := range []struct {
		name, want string
		run        func(context.Context) graphql.Response
	}{
		{"typed failure", public, func(ctx context.Context) graphql.Response {
			err := &golem.Error{Code: golem.ErrorCode(code), Message: "private provider detail"}
			return graphql.Response{Errors: []graphql.Error{graphql.PresentError(ctx, err, []any{"search"}, nil)}}
		}},
		{"forged response", generic, func(context.Context) graphql.Response {
			return graphql.Response{Errors: []graphql.Error{{Message: "private provider detail", Path: []any{"search"}, Extensions: map[string]any{"code": code}}}}
		}},
		{"unexpected failure", generic, func(ctx context.Context) graphql.Response {
			return graphql.Response{Errors: []graphql.Error{graphql.PresentError(ctx, errors.New("private provider detail"), []any{"search"}, nil)}}
		}},
		{"undeclared typed failure", generic, func(ctx context.Context) graphql.Response {
			err := &golem.Error{Code: golem.ErrorCode("UNLISTED_ERROR"), Message: "private provider detail"}
			return graphql.Response{Errors: []graphql.Error{graphql.PresentError(ctx, err, []any{"search"}, nil)}}
		}},
		{"ambiguous failures", generic, func(ctx context.Context) graphql.Response {
			err := &golem.Error{Code: golem.ErrorCode(code), Message: "private provider detail"}
			return graphql.Response{Errors: []graphql.Error{
				graphql.PresentError(ctx, err, []any{"search"}, nil),
				graphql.PresentError(ctx, errors.New("another private error"), []any{"other"}, nil),
			}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &testBackend{run: func(ctx context.Context, _, _ string, _ map[string]any) graphql.Response { return test.run(ctx) }}
			catalog := strings.Replace(string(backend.MCPCatalog()), `"operation":"query"`, `"operation":"query","publicErrors":{"EMBEDDING_UNAVAILABLE":"embedding provider is unavailable"}`, 1)
			tools, err := readCatalog([]byte(catalog), nil)
			if err != nil {
				t.Fatal(err)
			}
			result := executeRead(t.Context(), testConfig(backend), "reader", tools[0], json.RawMessage(`{"id":1}`))
			got := result.Content[0].(*sdk.TextContent).Text
			if !result.IsError || result.StructuredContent != nil || got != test.want {
				t.Fatalf("wire error = %q, want %q", got, test.want)
			}
		})
	}
}

type calendarParityBackend struct {
	testBackend
	replies graphql.MCPWriteResult
	writes  int
	reads   int
}

func (backend *calendarParityBackend) MCPWriteAvailable(string) bool { return true }

func (backend *calendarParityBackend) ExecuteMCPWrite(context.Context, string, string, string, map[string]any) graphql.MCPWriteResult {
	backend.writes++
	return backend.replies
}

func (backend *calendarParityBackend) ExecuteMCPTool(_ context.Context, principal, tool string, arguments map[string]any) graphql.Response {
	backend.reads++
	if principal != "reader" || tool != "calendar_write_status" || arguments["writeOpId"] != "saved-receipt" {
		return graphql.Response{}
	}
	return graphql.Response{Data: calendarParityData()}
}

func calendarParityData() map[string]any {
	return map[string]any{
		"writeOpId": "saved-receipt", "accountId": "account", "eventId": nil,
		"kind": "CREATE", "status": "PENDING", "attempts": "9007199254740993",
		"retryCount": "0", "reconcileCount": "0", "providerVersion": "", "errorCode": "",
		"createdAt": "2026-01-02T03:04:05Z", "completedAt": nil,
	}
}

func TestHermesCalendarCommittedRetryReturnsAuthorizedReceipt(t *testing.T) {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const output = `"jsonWire":true,"outputSchema":{"type":"object","properties":{
		"writeOpId":{"type":"string"},"accountId":{"type":"string"},
		"eventId":{"type":"string","x-golem-omit-null":true},
		"kind":{"type":"string","enum":["create"],"x-golem-enum-wire":{"CREATE":"create"}},
		"status":{"type":"string","enum":["pending"],"x-golem-enum-wire":{"PENDING":"pending"}},
		"attempts":{"type":"integer","x-golem-bigint":true},
		"retryCount":{"type":"integer","x-golem-bigint":true},"reconcileCount":{"type":"integer","x-golem-bigint":true},
		"providerVersion":{"type":"string"},"errorCode":{"type":"string"},"createdAt":{"type":"string"},
		"completedAt":{"anyOf":[{"type":"string"},{"type":"null"}]}
	},"required":["writeOpId","accountId","kind","status","attempts","retryCount","reconcileCount","providerVersion","errorCode","createdAt","completedAt"]}`
	const expected = `{"accountId":"account","attempts":9007199254740993,"completedAt":null,"createdAt":"2026-01-02T03:04:05Z","errorCode":"","kind":"create","providerVersion":"","reconcileCount":0,"retryCount":0,"status":"pending","writeOpId":"saved-receipt"}`
	catalog := `{"formatVersion":2,"tools":[{ ` + readNoteMetadata + `,"name":"calendar_write_status","description":"Read receipt","operation":"query","operationDigest":"` + digest + `",
	"inputSchema":{"type":"object","properties":{"writeOpId":{"type":"string"}},"required":["writeOpId"]},` + output + `},
	{` + writeNoteMetadata + `,"name":"calendar_create","description":"Create calendar event","operation":"mutation","operationDigest":"` + digest + `",
	"receiptLookup":{"tool":"calendar_write_status","argument":"writeOpId"},
	"inputSchema":{"type":"object","properties":{"idempotencyKey":{"type":"string"}},"required":["idempotencyKey"]},` + output + `}]}`
	keys := map[string]WriteKeySource{"calendar_create": {Location: WriteKeyArgument, Field: "idempotencyKey"}}
	tools, err := readCatalog([]byte(catalog), keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		state     graphql.MCPWriteState
		principal string
		replayed  bool
		eligible  bool
		wantData  bool
		wantReads int
	}{
		{"fresh commit", graphql.MCPWriteCommitted, "reader", false, true, true, 0},
		{"committed retry", graphql.MCPWriteCommitted, "reader", true, true, true, 1},
		{"status tool forbidden", graphql.MCPWriteCommitted, "reader", true, false, false, 0},
		{"other owner gets no result", graphql.MCPWriteCommitted, "other", true, true, false, 1},
		{"pending stops", graphql.MCPWritePending, "reader", true, true, false, 0},
		{"unknown stops", graphql.MCPWriteUnknown, "reader", true, true, false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &calendarParityBackend{replies: graphql.MCPWriteResult{
				State: test.state, Receipt: "saved-receipt", Replayed: test.replayed,
			}}
			if !test.replayed {
				backend.replies.Response = graphql.Response{Data: calendarParityData()}
			}
			config := testConfig(&backend.testBackend)
			config.Backend = backend
			config.Eligible = func(_ context.Context, _ string, tool Tool) bool {
				return tool.Name != "calendar_write_status" || test.eligible
			}
			config.MaxResponseBytes = 1024
			result := executeWrite(t.Context(), config, backend, test.principal, tools[1], &sdk.CallToolParamsRaw{
				Arguments: json.RawMessage(`{"idempotencyKey":"same-key"}`),
			})
			if backend.reads != test.wantReads || backend.writes != 1 {
				t.Fatalf("receipt reads = %d, write dispatches = %d", backend.reads, backend.writes)
			}
			if !test.wantData {
				if result.StructuredContent != nil || !result.IsError {
					t.Fatalf("unavailable receipt result = %#v", result)
				}
				return
			}
			data, _ := json.Marshal(result.StructuredContent)
			if result.IsError || string(data) != expected || result.Content[0].(*sdk.TextContent).Text != expected {
				t.Fatalf("receipt data = %s, error = %t, text = %#v", data, result.IsError, result.Content)
			}
		})
	}
}
