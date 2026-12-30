package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/graphql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const readNoteMetadata = `"title":"Read Note","annotations":{"readOnlyHint":true,"destructiveHint":false,"idempotentHint":false,"openWorldHint":false}`
const writeNoteMetadata = `"title":"Change Note","annotations":{"readOnlyHint":false,"destructiveHint":true,"idempotentHint":true,"openWorldHint":false}`

type testBackend struct {
	calls atomic.Int32
	run   func(context.Context, string, string, map[string]any) graphql.Response
}

func (backend *testBackend) MCPCatalog() []byte {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return []byte(`{"formatVersion":2,"tools":[
	{` + readNoteMetadata + `,"name":"read_note","description":"Read one note","operation":"query","operationDigest":"` + digest + `",
	 "inputSchema":{"type":"object","properties":{"id":{"type":"integer"},"take":{"type":"integer","maximum":2}},"required":["id"],"additionalProperties":false},
	 "outputSchema":{"type":"object","properties":{"id":{"type":"integer"},"rows":{"type":"array","maxItems":2}},"required":["id"],"additionalProperties":false}},
	{` + writeNoteMetadata + `,"name":"write_note","description":"Change a note","operation":"mutation","operationDigest":"` + digest + `"}]}`)
}

func (backend *testBackend) ExecuteMCPTool(ctx context.Context, principal, name string, input map[string]any) graphql.Response {
	backend.calls.Add(1)
	return backend.run(ctx, principal, name, input)
}

func testConfig(backend *testBackend) Config[string] {
	return Config[string]{
		Backend: backend, Name: "notes", Version: "test",
		ResolvePrincipal: func(request *http.Request) (string, error) {
			if principal := request.Header.Get("Authorization"); principal != "" {
				return principal, nil
			}
			return "", errors.New("private authentication detail")
		},
		Eligible: func(_ context.Context, principal string, tool Tool) bool {
			return principal == "reader" && tool.Name == "read_note"
		},
	}
}

type credentialTransport string

func (transport credentialTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", string(transport))
	return http.DefaultTransport.RoundTrip(request)
}

func TestStreamableHTTPReadIsolationAndPrecision(t *testing.T) {
	backend := &testBackend{run: func(_ context.Context, principal, name string, input map[string]any) graphql.Response {
		if principal != "reader" || name != "read_note" {
			t.Errorf("dispatched %q for %q", name, principal)
		}
		return graphql.Response{Data: map[string]any{"id": input["id"]}}
	}}
	handler, err := New(testConfig(backend))
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(handler)
	defer host.Close()

	for _, revision := range []string{"2025-03-26", "2025-06-18", "2025-11-25", "2026-07-28"} {
		t.Run(revision, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			connect := func(principal string) *sdk.ClientSession {
				t.Helper()
				client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "test"}, nil)
				session, err := client.Connect(ctx, &sdk.StreamableClientTransport{
					Endpoint: host.URL, HTTPClient: &http.Client{Transport: credentialTransport(principal)},
				}, &sdk.ClientSessionOptions{ProtocolVersion: revision})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = session.Close() })
				return session
			}
			reader, denied := connect("reader"), connect("denied")
			tools, err := reader.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "read_note" || tools.Tools[0].Title != "Read Note" {
				t.Fatalf("reader inventory = %+v, %v", tools, err)
			}
			tools, err = denied.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 0 {
				t.Fatalf("denied inventory = %+v, %v", tools, err)
			}
			baseline := backend.calls.Load()
			arguments := map[string]any{"id": json.Number("9007199254740993")}
			for _, target := range []struct {
				session *sdk.ClientSession
				name    string
			}{{denied, "read_note"}, {reader, "write_note"}} {
				result, err := target.session.CallTool(ctx, &sdk.CallToolParams{Name: target.name, Arguments: arguments})
				if err == nil && (result == nil || !result.IsError) {
					t.Fatalf("unauthorized tool returned %#v", result)
				}
			}
			result, err := reader.CallTool(ctx, &sdk.CallToolParams{Name: "read_note", Arguments: map[string]any{"id": 7, "take": 3}})
			if err != nil || !result.IsError || backend.calls.Load() != baseline {
				t.Fatalf("invalid input reached backend: %#v, %v", result, err)
			}
			result, err = reader.CallTool(ctx, &sdk.CallToolParams{Name: "read_note", Arguments: arguments})
			if err != nil || result.IsError || backend.calls.Load() != baseline+1 {
				t.Fatalf("reader result = %#v, %v", result, err)
			}
			structured, _ := json.Marshal(result.StructuredContent)
			if string(structured) != "{\"id\":9007199254740993}" || result.Content[0].(*sdk.TextContent).Text != string(structured) {
				t.Fatalf("structured = %s, text = %#v", structured, result.Content)
			}
		})
	}
}

func TestReadToolRejectsInvalidResultsAndRedactsErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		run  func(context.Context, string, string, map[string]any) graphql.Response
	}{
		{"errors", func(context.Context, string, string, map[string]any) graphql.Response {
			return graphql.Response{Errors: []graphql.Error{{Message: "private details"}}, Data: map[string]any{"id": 7}}
		}},
		{"schema limit", func(context.Context, string, string, map[string]any) graphql.Response {
			return graphql.Response{Data: map[string]any{"id": 7, "rows": []string{"one", "two", "three"}}}
		}},
		{"cancellation", func(ctx context.Context, _, _ string, _ map[string]any) graphql.Response {
			<-ctx.Done()
			return graphql.Response{Data: map[string]any{"id": 7}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &testBackend{run: test.run}
			tools, err := readCatalog(backend.MCPCatalog(), nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			reply := executeRead(ctx, testConfig(backend), "reader", tools[0], json.RawMessage(`{"id":7}`))
			if !reply.IsError || reply.StructuredContent != nil || strings.Contains(reply.Content[0].(*sdk.TextContent).Text, "private details") {
				t.Fatalf("bad response was not safely refused: %#v", reply)
			}
		})
	}
}

func TestToolsListPublishesExplicitHints(t *testing.T) {
	handler, err := New(testConfig(&testBackend{}))
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2025-11-25")
	request.Header.Set("Authorization", "reader")
	reply := httptest.NewRecorder()
	handler.ServeHTTP(reply, request)
	var result struct {
		Result struct {
			Tools []struct {
				Title       string          `json:"title"`
				Annotations map[string]bool `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &result); err != nil || len(result.Result.Tools) != 1 {
		t.Fatalf("tools/list response: %s (%v)", reply.Body.String(), err)
	}
	tool := result.Result.Tools[0]
	if tool.Title != "Read Note" {
		t.Fatalf("title = %q", tool.Title)
	}
	for hint, expected := range map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false} {
		if got, exists := tool.Annotations[hint]; !exists || got != expected {
			t.Errorf("%s = %t (present %t), want %t", hint, got, exists, expected)
		}
	}
}

func TestCatalogRejectsInvalidMetadataBeforeWriteRegistration(t *testing.T) {
	source := string((&testBackend{}).MCPCatalog())
	for _, test := range []struct{ name, old, updated string }{
		{"prior version", `"formatVersion":2`, `"formatVersion":1`},
		{"missing title", `"title":"Read Note",`, ""},
		{"blank title", `"title":"Read Note"`, `"title":"  "`},
		{"missing hint", `,"idempotentHint":false`, ""},
		{"null hint", `"destructiveHint":false`, `"destructiveHint":null`},
		{"wrong hint type", `"openWorldHint":false`, `"openWorldHint":"false"`},
		{"unregistered write missing metadata", writeNoteMetadata + ",", ""},
		{"unregistered write claims read-only", `"readOnlyHint":false`, `"readOnlyHint":true`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := readCatalog([]byte(strings.Replace(source, test.old, test.updated, 1)), nil); err == nil {
				t.Fatal("invalid catalog was accepted")
			}
		})
	}
}

func TestCallerScopedMetadataIsPrivateWithZeroTTL(t *testing.T) {
	handler, err := New(testConfig(&testBackend{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		method    string
		principal string
		wantTools int
	}{
		{name: "discovery", method: "server/discover", principal: "reader"},
		{name: "visible tools", method: "tools/list", principal: "reader", wantTools: 1},
		{name: "filtered tools", method: "tools/list", principal: "denied"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const metadata = `"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
				`"io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},` +
				`"io.modelcontextprotocol/clientCapabilities":{}`
			body := `{"jsonrpc":"2.0","id":1,"method":"` + test.method + `","params":{"_meta":{` + metadata + `}}}`
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			request.Header.Set("Accept", "application/json, text/event-stream")
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("MCP-Protocol-Version", "2026-07-28")
			request.Header.Set("Mcp-Method", test.method)
			request.Header.Set("Authorization", test.principal)
			reply := httptest.NewRecorder()
			handler.ServeHTTP(reply, request)
			var envelope struct {
				Result struct {
					CacheScope string            `json:"cacheScope"`
					TTLMs      *int              `json:"ttlMs"`
					Tools      []json.RawMessage `json:"tools"`
				} `json:"result"`
			}
			if err := json.Unmarshal(reply.Body.Bytes(), &envelope); err != nil || reply.Code != http.StatusOK {
				t.Fatalf("%s HTTP %d: %s (%v)", test.method, reply.Code, reply.Body.String(), err)
			}
			response := reply.Result()
			defer response.Body.Close()
			if got := response.Header.Get("Cache-Control"); got != "private, no-store, no-transform" {
				t.Errorf("Cache-Control = %q, want private, no-store, no-transform", got)
			}
			result := envelope.Result
			if result.CacheScope != "private" || result.TTLMs == nil || *result.TTLMs != 0 || len(result.Tools) != test.wantTools {
				t.Fatalf("%s metadata or visibility: %s", test.method, reply.Body.String())
			}
		})
	}
}

func TestCallerScopedCacheHeaderOnFirstFlush(t *testing.T) {
	reply := httptest.NewRecorder()
	writer := &noStoreWriter{ResponseWriter: reply}
	writer.Header().Set("Cache-Control", "no-cache, no-transform")
	if err := http.NewResponseController(writer).Flush(); err != nil {
		t.Fatal(err)
	}
	response := reply.Result()
	defer response.Body.Close()
	if got := response.Header.Get("Cache-Control"); !reply.Flushed || got != "private, no-store, no-transform" {
		t.Fatalf("first flush = %t, Cache-Control = %q", reply.Flushed, got)
	}
}

func TestCallerScopedCacheHeaderOnSDKStream(t *testing.T) {
	handler, err := New(testConfig(&testBackend{}))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const body = `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}}}`
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "subscriptions/listen")
	request.Header.Set("Authorization", "reader")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if got := response.Header.Get("Content-Type"); response.StatusCode != http.StatusOK || !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("status = %d, Content-Type = %q", response.StatusCode, got)
	}
	if got := response.Header.Get("Cache-Control"); got != "private, no-store, no-transform" {
		t.Fatalf("Cache-Control = %q", got)
	}
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		if data, ok := strings.CutPrefix(scanner.Text(), "data:"); ok {
			var event struct{ Method string }
			if err := json.Unmarshal([]byte(data), &event); err != nil || event.Method != "notifications/subscriptions/acknowledged" {
				t.Fatalf("first event = %q (%v)", data, err)
			}
			return
		}
	}
	t.Fatalf("stream ended before acknowledgement: %v", scanner.Err())
}
