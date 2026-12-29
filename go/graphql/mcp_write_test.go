package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/eleven-am/golem/go/internal/commitreport"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/validator"
)

func TestMCPWriteBoundaryReportsDurability(t *testing.T) {
	for _, test := range []struct {
		name        string
		effectError string
		ambiguous   bool
		partial     bool
		claim       MCPWriteClaim
		want        MCPWriteState
		invocations int
		records     int
	}{
		{name: "consent refused", claim: MCPWriteClaim{State: MCPWriteDenied}, want: MCPWriteDenied},
		{name: "pending receipt", claim: MCPWriteClaim{State: MCPWritePending, Receipt: "r1"}, want: MCPWritePending},
		{name: "committed duplicate", claim: MCPWriteClaim{State: MCPWriteCommitted, Receipt: "r1"}, want: MCPWriteCommitted},
		{name: "new write", claim: MCPWriteClaim{Execute: true, Receipt: "r1"}, want: MCPWriteCommitted, invocations: 1, records: 1},
		{name: "failed effect", effectError: "CONFLICT", claim: MCPWriteClaim{Execute: true, Receipt: "r1"}, want: MCPWriteDenied, invocations: 1},
		{name: "result unavailable", effectError: "COMMITTED_RESULT_UNAVAILABLE", claim: MCPWriteClaim{Execute: true, Receipt: "r1"}, want: MCPWriteCommitted, invocations: 1, records: 1},
		{name: "partial result", effectError: "INTERNAL_SERVER_ERROR", partial: true, claim: MCPWriteClaim{Execute: true, Receipt: "r1"}, want: MCPWriteCommitted, invocations: 1, records: 1},
		{name: "unknown commit", ambiguous: true, claim: MCPWriteClaim{Execute: true, Receipt: "r1"}, want: MCPWriteUnknown, invocations: 1, records: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			invocations, records := 0, 0
			hooks := MCPWriteHooks[string, int]{
				Claim: func(context.Context, string, int, MCPWriteAttempt) (MCPWriteClaim, error) {
					return test.claim, nil
				},
				Record: func(context.Context, string, int, MCPWriteAttempt, string) error {
					records++
					return nil
				},
			}
			boundary, err := NewMCPWriteBoundary(hooks, func(ctx context.Context, caller CallerExecution, run func(context.Context, int, CallerExecution) error) error {
				if err := run(ctx, 1, caller); err != nil {
					return fmt.Errorf("transaction rolled back: %w", err)
				}
				if test.ambiguous {
					commitreport.From(ctx).Unknown()
					return errors.New("private commit cause")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, report := commitreport.Install(t.Context())
			result := boundary(ctx, "caller", nil, MCPWriteAttempt{Tool: "create_note", IdempotencyKey: "key"}, func(context.Context, CallerExecution) Response {
				invocations++
				if test.effectError != "" {
					response := Response{Errors: []Error{publicError(test.effectError, "effect diagnostic")}}
					if test.partial {
						response.Data = map[string]any{"result": "created"}
					}
					return response
				}
				return Response{Data: map[string]any{"result": "created"}}
			})
			if result.State != test.want || invocations != test.invocations || records != test.records {
				t.Fatalf("outcome=%+v invocations=%d receipts=%d", result, invocations, records)
			}
			if result.Replayed != (test.claim.State == MCPWriteCommitted) {
				t.Fatalf("unexpected replay signal: %+v", result)
			}
			if test.want == MCPWriteDenied && result.Receipt != "" {
				t.Fatalf("refusal leaked rolled-back receipt %q", result.Receipt)
			}
			if test.ambiguous {
				state, present := report.State()
				if !present || state != "UNKNOWN" || result.Receipt != "r1" || result.Response.Data != nil || len(result.Response.Errors) != 0 {
					t.Fatalf("unknown result exposed provisional data: %+v, report=%s", result, state)
				}
			}
			if test.effectError == "COMMITTED_RESULT_UNAVAILABLE" {
				state, present := report.State()
				if !present || state != "PARTIAL" || result.Receipt != "r1" || len(result.Response.Errors) != 1 {
					t.Fatalf("lost committed result failure: %+v, report=%s", result, state)
				}
			}
		})
	}
}

func TestMCPWriteArgumentsUseCoercedNumbersWithoutLosingBigInt(t *testing.T) {
	schema := gqlparser.MustLoadSchema(&ast.Source{Input: "scalar BigInt\ntype Query { remaining: Float }\ntype Mutation { spend(id: BigInt!, amount: Float!): Float }"})
	query := gqlparser.MustLoadQuery(schema, "mutation Apply($id: BigInt!, $amount: Float!) { spend(id: $id, amount: $amount) }")
	var got []string
	for _, test := range []struct{ id, amount string }{{"9007199254740992", "1"}, {"9007199254740992", "1.0"}, {"9007199254740993", "1.0"}} {
		variables, err := validator.VariableValues(schema, query.Operations[0], map[string]any{"id": json.Number(test.id), "amount": json.Number(test.amount)})
		if err != nil {
			t.Fatal(err)
		}
		dispatch := mcpWriteDispatch{
			run: func(_ context.Context, _ CallerExecution, attempt MCPWriteAttempt, _ func(context.Context, CallerExecution) Response) MCPWriteResult {
				got = append(got, string(attempt.Arguments))
				return MCPWriteResult{State: MCPWriteDenied}
			},
		}
		dispatch.execute(t.Context(), nil, Operation{Variables: variables}, nil)
	}
	want := []string{`{"amount":1,"id":9007199254740992}`, `{"amount":1,"id":9007199254740992}`, `{"amount":1,"id":9007199254740993}`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized write arguments=%s, want %s", got, want)
	}
}
