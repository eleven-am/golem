package graphql

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

type resourceBudgetExecutor struct{ data map[string]any }

func (e resourceBudgetExecutor) Execute(context.Context, string, Operation) Response {
	return Response{Data: e.data}
}

func (resourceBudgetExecutor) ListBounds() ListBounds { return ListBounds{} }

func TestMCPResourceUsesEncodedGraphQLResultBudget(t *testing.T) {
	const schema = `type Query { statement: Statement! }
 type Statement { filename: String!, resource: Resource! }
 type Resource { uri: String!, mimeType: String!, blob: String! }`
	const query = "query GetStatement { statement { filename resource { uri mimeType blob } } }"
	pdf := "%PDF-1.7\n" + strings.Repeat("x", 96) + "\n%%EOF"
	blob := base64.StdEncoding.EncodeToString([]byte(pdf))
	data := map[string]any{"statement": map[string]any{"filename": "statement.pdf", "resource": map[string]any{
		"uri": "nabu://statement.pdf", "mimeType": "application/pdf", "blob": blob,
	}}}
	wire, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{len(wire), len(wire) - 1} {
		server, err := NewServer(schema, Config[string]{
			PrincipalFromContext: func(context.Context) (string, bool) { return "alice", true },
			ReportInternalError:  func(context.Context, error) {},
			Limits:               Limits{MaxResultBytes: limit},
		}, resourceBudgetExecutor{data})
		if err != nil {
			t.Fatal(err)
		}
		catalog := []byte(`{"formatVersion":2,"tools":[{"name":"get_statement","operationDigest":"` + fixedMCPDigest([]byte(query)) + `","flatRoot":"statement","embeddedResourceMimeType":"application/pdf"}]}`)
		runtime, err := NewGeneratedMCPRuntime(catalog, []MCPFixedTool{{Name: "get_statement", Document: query, OperationName: "GetStatement"}}, server, nil)
		if err != nil {
			t.Fatal(err)
		}
		result := runtime.ExecuteMCPTool(t.Context(), "alice", "get_statement", nil)
		if limit == len(wire) {
			if got, _ := json.Marshal(result.Data); len(result.Errors) != 0 || !strings.Contains(string(got), blob) {
				t.Fatalf("valid encoded result = %+v", result)
			}
		} else if result.Data != nil || len(result.Errors) != 1 || result.Errors[0].Extensions["code"] != "LIMIT_EXCEEDED" {
			t.Fatalf("encoded overflow = %+v", result)
		}
	}
}
