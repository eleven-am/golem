package graphql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type fixedToolTestExecutor struct {
	calls int
}

func (executor *fixedToolTestExecutor) Execute(_ context.Context, principal string, operation Operation) Response {
	executor.calls++
	return Response{Data: map[string]any{"value": principal + ":" + operation.Variables["value"].(string)}}
}

func (*fixedToolTestExecutor) ListBounds() ListBounds { return ListBounds{} }

func TestMCPRuntimeRejectsMultipleWriteBoundaries(t *testing.T) {
	runtime, err := NewMCPRuntime[string](nil, nil, nil, nil, nil, nil)
	if runtime != nil || err == nil || err.Error() != "MCP runtime accepts one write boundary" {
		t.Fatalf("runtime=%v error=%v, want the duplicate-boundary error", runtime, err)
	}
}

func TestMCPRuntimeDispatchesFixedQueriesOnly(t *testing.T) {
	newServer := func() (*Server[string], *fixedToolTestExecutor) {
		t.Helper()
		executor := &fixedToolTestExecutor{}
		server, err := NewServer("type Query { value(value: String!): String }", Config[string]{
			PrincipalFromContext: func(context.Context) (string, bool) { return "", false },
			ReportInternalError:  func(context.Context, error) {},
		}, executor)
		if err != nil {
			t.Fatal(err)
		}
		return server, executor
	}
	public, publicExecutor := newServer()
	private, privateExecutor := newServer()
	catalog := []byte("{}")
	runtime, err := NewMCPRuntime(catalog, []MCPFixedTool{
		{Name: "public", OperationName: "Public", Document: "query Public($value: String!) { value(value: $value) }"},
		{Name: "private", OperationName: "Private", Document: "query Private($value: String!) { value(value: $value) }", Private: true},
		{Name: "write", OperationName: "Write", Document: "mutation Write { create }"},
	}, public, private)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, name := range []string{"public", "private"} {
		response := runtime.ExecuteMCPTool(ctx, "principal", name, map[string]any{"value": "argument"})
		if data, ok := response.Data.(map[string]any); len(response.Errors) != 0 || !ok || data["value"] != "principal:argument" {
			t.Fatalf("%s response = %#v", name, response)
		}
	}
	for _, name := range []string{"missing", "write"} {
		if response := runtime.ExecuteMCPTool(ctx, "principal", name, nil); len(response.Errors) == 0 {
			t.Fatalf("tool %q was accepted", name)
		}
	}
	if response := runtime.ExecuteMCPTool(ctx, "principal", "private", nil); len(response.Errors) == 0 {
		t.Fatal("ordinary GraphQL required variable validation was bypassed")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if response := runtime.ExecuteMCPTool(canceled, "principal", "private", map[string]any{"value": "argument"}); len(response.Errors) == 0 {
		t.Fatal("canceled tool call was accepted")
	}
	if publicExecutor.calls != 1 || privateExecutor.calls != 1 {
		t.Fatalf("executions: public=%d private=%d", publicExecutor.calls, privateExecutor.calls)
	}
	catalog[0] = 'x'
	runtime.MCPCatalog()[1] = 'x'
	if string(runtime.MCPCatalog()) != "{}" {
		t.Fatal("catalog was not copy isolated")
	}
}

func TestMCPRuntimeFlatReadUsesTheRecordedResponseKey(t *testing.T) {
	server, err := NewServer("type Query { currentPerson: Person! } type Person { id: String!, displayName: String! }", Config[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "", false },
		ReportInternalError:  func(context.Context, error) {},
	}, flatReadTestExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	query := "query CurrentPerson { current_person: currentPerson { id displayName } }"
	catalog := []byte(`{"formatVersion":2,"tools":[{"name":"flat","operationDigest":"` + fixedMCPDigest([]byte(query)) + `","flatRoot":"current_person"}]}`)
	runtime, err := NewGeneratedMCPRuntime(catalog, []MCPFixedTool{
		{Name: "wrapped", Document: query, OperationName: "CurrentPerson"},
		{Name: "flat", Document: query, OperationName: "CurrentPerson"},
	}, server, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewGeneratedMCPRuntime(catalog, []MCPFixedTool{{Name: "flat", Document: query + " ", OperationName: "CurrentPerson"}}, server, nil)
	if err == nil || !strings.Contains(err.Error(), "must match the generated fixed operation") {
		t.Fatalf("mismatched document = %v", err)
	}
	for name, want := range map[string]string{
		"flat":    `{"displayName":"Test Person","id":"reader"}`,
		"wrapped": `{"current_person":{"displayName":"Test Person","id":"reader"}}`,
	} {
		result := runtime.ExecuteMCPTool(t.Context(), "reader", name, nil)
		encoded, err := json.Marshal(result.Data)
		if err != nil || len(result.Errors) != 0 || string(encoded) != want {
			t.Fatalf("%s result = %s, errors = %v, encode = %v", name, encoded, result.Errors, err)
		}
	}
	denied := runtime.ExecuteMCPTool(t.Context(), "denied", "flat", nil)
	if len(denied.Errors) != 1 || denied.Errors[0].Extensions["code"] != "FORBIDDEN" || denied.Data != nil {
		t.Fatalf("denied tool = %+v", denied)
	}
}

type flatReadTestExecutor struct{}

func (flatReadTestExecutor) Execute(_ context.Context, principal string, _ Operation) Response {
	if principal == "denied" {
		return Response{Errors: []Error{publicError("FORBIDDEN", "denied")}}
	}
	return Response{Data: map[string]any{"current_person": map[string]any{"id": principal, "displayName": "Test Person"}}}
}

func (flatReadTestExecutor) ListBounds() ListBounds { return ListBounds{} }

func TestMCPFixedReadComplexityIsScopedAndStillBounded(t *testing.T) {
	const sdl = "type Query { value(value: String!, extra: [Int!]): String }"
	const query = "query Fixed($value: String!, $extra: [Int!]) { value(value: $value, extra: $extra) other: value(value: $value) }"
	executor := &fixedToolTestExecutor{}
	server, err := NewServer(sdl, Config[string]{
		Limits:               Limits{MaxComplexity: 1, MaxListItems: 2, MaxResultBytes: 64},
		PrincipalFromContext: func(context.Context) (string, bool) { return "", false },
		ReportInternalError:  func(context.Context, error) {},
	}, executor)
	if err != nil {
		t.Fatal(err)
	}
	digest := fixedMCPDigest([]byte(query))
	catalog := []byte(`{"formatVersion":2,"tools":[
		{"name":"reviewed","operationDigest":"` + digest + `","readComplexity":2},
		{"name":"smaller","operationDigest":"` + digest + `","readComplexity":1}]}`)
	runtime, err := NewGeneratedMCPRuntime(catalog, []MCPFixedTool{
		{Name: "default", OperationName: "Fixed", Document: query},
		{Name: "reviewed", OperationName: "Fixed", Document: query},
		{Name: "smaller", OperationName: "Fixed", Document: query},
	}, server, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	args := map[string]any{"value": "ok"}
	assertLimit := func(response Response, code string) {
		t.Helper()
		if len(response.Errors) != 1 || response.Errors[0].Extensions["code"] != code {
			t.Fatalf("response = %+v; want %s", response, code)
		}
	}
	for _, name := range []string{"default", "smaller"} {
		assertLimit(runtime.ExecuteMCPTool(ctx, "reader", name, args), "QUERY_LIMIT_EXCEEDED")
	}
	assertLimit(server.Execute(ctx, "reader", Request{Query: query, OperationName: "Fixed", Variables: args}), "QUERY_LIMIT_EXCEEDED")
	assertLimit(runtime.ExecuteMCPTool(ctx, "reader", "reviewed", map[string]any{"value": "ok", "extra": []int{1, 2, 3}}), "INPUT_LIMIT_EXCEEDED")
	if executor.calls != 0 {
		t.Fatalf("rejected calls reached the resolver %d times", executor.calls)
	}
	allowed := runtime.ExecuteMCPTool(ctx, "reader", "reviewed", args)
	if len(allowed.Errors) != 0 || !reflect.DeepEqual(allowed.Data, map[string]any{"value": "reader:ok"}) {
		t.Fatalf("reviewed response = %+v", allowed)
	}
	assertLimit(server.Execute(ctx, "reader", Request{Query: query, OperationName: "Fixed", Variables: args}), "QUERY_LIMIT_EXCEEDED")
	assertLimit(runtime.ExecuteMCPTool(ctx, "reader", "default", args), "QUERY_LIMIT_EXCEEDED")
	tooLarge := runtime.ExecuteMCPTool(ctx, "reader", "reviewed", map[string]any{"value": strings.Repeat("x", 100)})
	if len(tooLarge.Errors) != 1 || tooLarge.Data != nil || executor.calls != 2 {
		t.Fatalf("reviewed response exceeding byte limit = %+v; calls=%d", tooLarge, executor.calls)
	}
}
