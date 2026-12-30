package graphql

import (
	"context"
	"encoding/json"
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
	runtime, err := NewMCPRuntime(nil, []MCPFixedTool{
		{Name: "wrapped", Document: query, OperationName: "CurrentPerson"},
		{Name: "flat", Document: query, OperationName: "CurrentPerson", FlatRoot: "current_person"},
	}, server, nil)
	if err != nil {
		t.Fatal(err)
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
