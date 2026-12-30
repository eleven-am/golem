package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/graphql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type testWriteBackend struct {
	testBackend
	available bool
	runWrite  func(context.Context, string, string, string, map[string]any) graphql.MCPWriteResult
}

func (backend *testWriteBackend) MCPCatalog() []byte {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return []byte(`{"formatVersion":2,"tools":[{` + writeNoteMetadata + `,"name":"write_note","description":"Change a note","operation":"mutation","operationDigest":"` + digest + `",
	"inputSchema":{"type":"object","properties":{"id":{"type":"integer"},"appKey":{"type":"string"}},"required":["id"],"additionalProperties":false},
	"outputSchema":{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"],"additionalProperties":false}}]}`)
}

func (backend *testWriteBackend) MCPWriteAvailable(name string) bool {
	return backend.available && name == "write_note"
}

func (backend *testWriteBackend) ExecuteMCPWrite(ctx context.Context, principal, name, key string, args map[string]any) graphql.MCPWriteResult {
	backend.calls.Add(1)
	return backend.runWrite(ctx, principal, name, key, args)
}

func writeTestConfig(backend *testWriteBackend) Config[string] {
	config := testConfig(&backend.testBackend)
	config.Backend = backend
	config.Eligible = func(_ context.Context, principal string, tool Tool) bool {
		return principal == "writer" && tool.Name == "write_note"
	}
	config.WriteKeys = map[string]WriteKeySource{"write_note": {Location: WriteKeyMetadata, Field: "appKey"}}
	config.MaxResponseBytes = 32
	return config
}

func TestStreamableHTTPWriteRequiresAvailabilityEligibilityAndKey(t *testing.T) {
	var backend *testWriteBackend
	backend = &testWriteBackend{available: true, runWrite: func(_ context.Context, principal, name, key string, args map[string]any) graphql.MCPWriteResult {
		if principal != "writer" || name != "write_note" || key != "client-key" || args["id"] != json.Number("9007199254740993") {
			t.Errorf("unexpected write binding")
		}
		if backend.calls.Load() == 3 {
			return graphql.MCPWriteResult{State: graphql.MCPWriteCommitted, Receipt: "receipt-1", Replayed: true}
		}
		return graphql.MCPWriteResult{State: graphql.MCPWriteCommitted, Receipt: "receipt-1", Response: graphql.Response{Data: map[string]any{"id": args["id"]}}}
	}}
	config := writeTestConfig(backend)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	connect := func(config Config[string], principal string) *sdk.ClientSession {
		t.Helper()
		handler, err := New(config)
		if err != nil {
			t.Fatal(err)
		}
		host := httptest.NewServer(handler)
		t.Cleanup(host.Close)
		client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "test"}, nil)
		session, err := client.Connect(ctx, &sdk.StreamableClientTransport{
			Endpoint: host.URL, HTTPClient: &http.Client{Transport: credentialTransport(principal)},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}

	withoutKey := config
	withoutKey.WriteKeys = nil
	missingArgument := config
	missingArgument.WriteKeys = map[string]WriteKeySource{"write_note": {Location: WriteKeyArgument, Field: "unknownField"}}
	if _, err := New(missingArgument); err == nil || !strings.Contains(err.Error(), "registered write key argument") {
		t.Fatalf("undeclared key argument was admitted: %v", err)
	}
	withoutBackend := config
	withoutBackend.Backend = &backend.testBackend
	unavailable := config
	unavailable.Backend = &testWriteBackend{}
	for _, entry := range []struct {
		config    Config[string]
		principal string
	}{{withoutKey, "writer"}, {withoutBackend, "writer"}, {unavailable, "writer"}, {config, "reader"}} {
		session := connect(entry.config, entry.principal)
		tools, err := session.ListTools(ctx, nil)
		if err != nil || len(tools.Tools) != 0 {
			t.Fatalf("unavailable write inventory = %+v, %v", tools, err)
		}
	}
	writer := connect(config, "writer")
	tools, err := writer.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Annotations == nil || tools.Tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("write inventory = %+v, %v", tools, err)
	}
	call := &sdk.CallToolParams{Name: "write_note", Arguments: map[string]any{"id": "invalid"}}
	if result, err := writer.CallTool(ctx, call); err != nil || !result.IsError || backend.calls.Load() != 0 {
		t.Fatalf("invalid input reached the write backend: %+v, %v", result, err)
	}
	call.Arguments = map[string]any{"id": json.Number("9007199254740993")}
	if result, err := writer.CallTool(ctx, call); err != nil || !result.IsError || backend.calls.Load() != 0 ||
		strings.Contains(result.Content[0].(*sdk.TextContent).Text, "private") {
		t.Fatalf("missing key reached the backend or leaked details: %+v, %v", result, err)
	}
	call.Meta = sdk.Meta{"appKey": "client-key"}
	result, err := writer.CallTool(ctx, call)
	if err != nil || result.IsError || backend.calls.Load() != 1 {
		t.Fatalf("valid write = %+v, %v", result, err)
	}
	meta, _ := json.Marshal(result.Meta["golem"])
	text := result.Content[0].(*sdk.TextContent).Text
	if string(meta) != `{"receipt":"receipt-1","state":"committed"}` || text != `{"id":9007199254740993}` || result.StructuredContent == nil {
		t.Fatalf("valid write response = %+v", result)
	}

	checkConflict := func(session *sdk.ClientSession, expectedCalls int32) {
		t.Helper()
		conflicting := &sdk.CallToolParams{
			Name: "write_note", Meta: sdk.Meta{"appKey": "different-key"},
			Arguments: map[string]any{"id": json.Number("9007199254740993"), "appKey": "client-key"},
		}
		result, err := session.CallTool(ctx, conflicting)
		if err != nil || !result.IsError || backend.calls.Load() != expectedCalls {
			t.Fatalf("conflicting key sources reached the backend: %+v, %v", result, err)
		}
		meta, _ := json.Marshal(result.Meta["golem"])
		if string(meta) != `{"code":"CONFLICT","receipt":"","state":"denied"}` {
			t.Fatalf("conflicting sources were not classified: %s", meta)
		}
	}
	checkConflict(writer, 1)
	config.WriteKeys = map[string]WriteKeySource{"write_note": {Location: WriteKeyArgument, Field: "appKey"}}
	fromArgument := connect(config, "writer")
	checkConflict(fromArgument, 1)
	result, err = fromArgument.CallTool(ctx, call)
	if err != nil || !result.IsError || backend.calls.Load() != 1 {
		t.Fatalf("metadata was accepted for an argument-only tool: %+v, %v", result, err)
	}
	call.Meta = nil
	call.Arguments = map[string]any{"id": json.Number("9007199254740993"), "appKey": "client-key"}
	result, err = fromArgument.CallTool(ctx, call)
	if err != nil || result.IsError || backend.calls.Load() != 2 {
		t.Fatalf("registered argument key was refused: %+v, %v", result, err)
	}
	replayed, err := fromArgument.CallTool(ctx, call)
	if err != nil || replayed.IsError || replayed.StructuredContent != nil || backend.calls.Load() != 3 {
		t.Fatalf("receipt replay = %+v, %v", replayed, err)
	}
	meta, _ = json.Marshal(replayed.Meta["golem"])
	if string(meta) != `{"receipt":"receipt-1","state":"committed"}` {
		t.Fatalf("receipt replay lost its state: %s", meta)
	}
}

func TestWriteResultsPreserveDurableStateWithoutReturningUnvalidatedData(t *testing.T) {
	tests := []struct {
		name      string
		state     graphql.MCPWriteState
		response  graphql.Response
		cancel    bool
		wantCode  string
		wantState graphql.MCPWriteState
	}{
		{name: "duplicate", state: graphql.MCPWriteCommitted, wantCode: "COMMITTED_RESULT_UNAVAILABLE"},
		{name: "malformed", state: graphql.MCPWriteCommitted, response: graphql.Response{Data: map[string]any{"id": "private value"}}, wantCode: "COMMITTED_RESULT_UNAVAILABLE"},
		{name: "budget", state: graphql.MCPWriteCommitted, response: graphql.Response{Data: map[string]any{"id": 1, "extra": strings.Repeat("x", 32)}}, wantCode: "COMMITTED_RESULT_UNAVAILABLE"},
		{name: "expired committed", state: graphql.MCPWriteCommitted, response: graphql.Response{Data: map[string]any{"id": 1}}, cancel: true, wantCode: "COMMITTED_RESULT_UNAVAILABLE"},
		{name: "expired unknown", state: graphql.MCPWriteUnknown, cancel: true, wantCode: "MCP_WRITE_UNKNOWN"},
		{name: "pending", state: graphql.MCPWritePending, response: graphql.Response{Data: map[string]any{"id": 1}}, wantCode: "MCP_WRITE_PENDING"},
		{name: "denied", state: graphql.MCPWriteDenied, response: graphql.Response{Errors: []graphql.Error{{Message: "private details", Extensions: map[string]any{"code": "FORBIDDEN"}}}}, wantCode: "FORBIDDEN"},
		{name: "rolled back", state: graphql.MCPWriteDenied, response: graphql.Response{Errors: []graphql.Error{{Message: "private details", Extensions: map[string]any{"code": "INTERNAL_SERVER_ERROR"}}}}, wantCode: "MCP_WRITE_NOT_APPLIED"},
		{name: "unrecognized", state: "private state", wantCode: "MCP_WRITE_UNKNOWN", wantState: graphql.MCPWriteUnknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			backend := &testWriteBackend{available: true, runWrite: func(context.Context, string, string, string, map[string]any) graphql.MCPWriteResult {
				if test.cancel {
					cancel()
				}
				return graphql.MCPWriteResult{State: test.state, Receipt: "status-reference", Response: test.response}
			}}
			tools, err := readCatalog(backend.MCPCatalog(), writeTestConfig(backend).WriteKeys)
			if err != nil {
				t.Fatal(err)
			}
			result := executeWrite(ctx, writeTestConfig(backend), backend, "writer", tools[0], &sdk.CallToolParamsRaw{
				Meta: sdk.Meta{"appKey": "client-key"}, Arguments: json.RawMessage(`{"id":1}`),
			})
			state := test.wantState
			if state == "" {
				state = test.state
			}
			receipt := "status-reference"
			if state == graphql.MCPWriteDenied {
				receipt = ""
			}
			meta := result.Meta["golem"].(map[string]string)
			if !result.IsError || result.StructuredContent != nil || backend.calls.Load() != 1 ||
				meta["state"] != string(state) || meta["code"] != test.wantCode || meta["receipt"] != receipt ||
				strings.Contains(result.Content[0].(*sdk.TextContent).Text, "private") {
				t.Fatalf("unexpected outcome: %+v", result)
			}
		})
	}
}

func TestDeniedWriteCodesAndEmptyReceipt(t *testing.T) {
	allowed := []string{
		"FORBIDDEN", "UNAUTHENTICATED", "NOT_FOUND", "CONFLICT", "BAD_REQUEST", "BAD_USER_INPUT",
		"GRAPHQL_PARSE_FAILED", "GRAPHQL_VALIDATION_FAILED", "INPUT_LIMIT_EXCEEDED", "LIMIT_EXCEEDED",
		"QUERY_LIMIT_EXCEEDED", "DEADLINE_EXCEEDED", "MCP_WRITE_NOT_APPLIED", "P9_SEMANTIC_GENERATION",
	}
	for _, code := range append(allowed, "", "INTERNAL_SERVER_ERROR", "SERVICE_UNAVAILABLE", "private-unknown-code") {
		t.Run(code, func(t *testing.T) {
			backend := &testWriteBackend{available: true, runWrite: func(context.Context, string, string, string, map[string]any) graphql.MCPWriteResult {
				result := graphql.MCPWriteResult{State: graphql.MCPWriteDenied, Receipt: "provisional"}
				if code != "" {
					result.Response.Errors = []graphql.Error{{Extensions: map[string]any{"code": code}}}
				}
				return result
			}}
			config := writeTestConfig(backend)
			tools, err := readCatalog(backend.MCPCatalog(), config.WriteKeys)
			if err != nil {
				t.Fatal(err)
			}
			result := executeWrite(t.Context(), config, backend, "writer", tools[0], &sdk.CallToolParamsRaw{
				Meta: sdk.Meta{"appKey": "client-key"}, Arguments: json.RawMessage(`{"id":1}`),
			})
			meta := result.Meta["golem"].(map[string]string)
			want := "MCP_WRITE_NOT_APPLIED"
			if code == "" {
				want = "FORBIDDEN"
			} else if slices.Contains(allowed, code) {
				want = code
			}
			if !result.IsError || meta["state"] != "denied" || meta["receipt"] != "" || meta["code"] != want || !slices.Contains(allowed, meta["code"]) {
				t.Fatalf("denied result outside the public contract: %+v", result)
			}
		})
	}
}
