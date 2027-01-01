package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
)

type prepareWriteExecutor struct {
	calls int
}

func (executor *prepareWriteExecutor) Execute(ctx context.Context, _ string, operation Operation) Response {
	executor.calls++
	return ctx.Value(mcpWriteContextKey{}).(*mcpWriteDispatch).execute(ctx, nil, operation, nil)
}

func (*prepareWriteExecutor) ListBounds() ListBounds { return ListBounds{} }

func TestPrepareMCPWriteUsesExactNormalizedAttempt(t *testing.T) {
	executor := &prepareWriteExecutor{}
	server, err := NewServer("scalar BigInt\ntype Query { value: String }\ntype Mutation { spend(id: BigInt!, amount: Float!): Float }", Config[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "", false },
		ReportInternalError:  func(context.Context, error) {},
	}, mcpPrivateExecutor[string]{executor})
	if err != nil {
		t.Fatal(err)
	}
	var claimed MCPWriteAttempt
	transactions, claims, records := 0, 0, 0
	boundary, err := NewMCPWriteBoundary(MCPWriteHooks[string, int]{
		Claim: func(_ context.Context, principal string, _ int, attempt MCPWriteAttempt) (MCPWriteClaim, error) {
			if principal != "alice" {
				t.Fatalf("principal = %q", principal)
			}
			claims++
			claimed = attempt
			return MCPWriteClaim{State: MCPWriteDenied}, nil
		},
		Record: func(context.Context, string, int, MCPWriteAttempt, string) error {
			records++
			return nil
		},
	}, func(ctx context.Context, caller CallerExecution, callback func(context.Context, int, CallerExecution) error) error {
		transactions++
		return callback(ctx, 1, caller)
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := NewMCPRuntime([]byte("{}"), []MCPFixedTool{{Name: "spend", OperationName: "Apply", Document: "mutation Apply($id: BigInt!, $amount: Float! = 1.0) { spend(id: $id, amount: $amount) }", Private: true}}, nil, server, boundary)
	if err != nil {
		t.Fatal(err)
	}
	variables := map[string]any{"id": json.Number("9007199254740993")}
	attempt, failures := runtime.PrepareMCPWrite(t.Context(), "spend", "key", variables)
	if len(failures) != 0 || executor.calls != 0 || transactions != 0 || claims != 0 || records != 0 ||
		attempt.Tool != "spend" || attempt.IdempotencyKey != "key" || attempt.CatalogDigest != runtime.catalogDigest ||
		attempt.OperationDigest != runtime.writes["spend"].digest || string(attempt.Arguments) != `{"amount":1,"id":9007199254740993}` {
		t.Fatalf("attempt=%+v arguments=%s failures=%+v executions=%d transactions=%d claims=%d records=%d", attempt, attempt.Arguments, failures, executor.calls, transactions, claims, records)
	}
	result := runtime.ExecuteMCPWrite(t.Context(), "alice", "spend", "key", variables)
	preparedArgs, claimArgs := attempt.Arguments, claimed.Arguments
	attempt.Arguments, claimed.Arguments = nil, nil
	if result.State != MCPWriteDenied || transactions != 1 || claims != 1 || records != 0 ||
		attempt.Tool != claimed.Tool || attempt.CatalogDigest != claimed.CatalogDigest || attempt.OperationDigest != claimed.OperationDigest ||
		attempt.IdempotencyKey != claimed.IdempotencyKey || !bytes.Equal(preparedArgs, claimArgs) {
		t.Fatalf("prepare=%+v(%s) claim=%+v(%s) result=%+v, transactions=%d claims=%d records=%d", attempt, preparedArgs, claimed, claimArgs, result, transactions, claims, records)
	}
}
