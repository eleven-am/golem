package mcp

import (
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

type testBackend struct {
	calls atomic.Int32
	run   func(context.Context, string, string, map[string]any) graphql.Response
}

func (backend *testBackend) MCPCatalog() []byte {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return []byte(`{"formatVersion":1,"tools":[
	{"name":"read_note","description":"Read one note","operation":"query","operationDigest":"` + digest + `",
	 "inputSchema":{"type":"object","properties":{"id":{"type":"integer"},"take":{"type":"integer","maximum":2}},"required":["id"],"additionalProperties":false},
	 "outputSchema":{"type":"object","properties":{"id":{"type":"integer"},"rows":{"type":"array","maxItems":2}},"required":["id"],"additionalProperties":false}},
	{"name":"write_note","description":"Change a note","operation":"mutation","operationDigest":"` + digest + `"}]}`)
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
			if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "read_note" {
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
