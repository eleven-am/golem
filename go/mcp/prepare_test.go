package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/eleven-am/golem/go/graphql"
)

type prepareTestBackend struct {
	*testWriteBackend
	prepares int
}

func (backend *prepareTestBackend) PrepareMCPWrite(_ context.Context, name, key string, args map[string]any) (graphql.MCPWriteAttempt, []graphql.Error) {
	backend.prepares++
	payload, _ := json.Marshal(args)
	return graphql.MCPWriteAttempt{Tool: name, IdempotencyKey: key, Arguments: payload}, nil
}

func TestWritePreparerUsesReviewedEligibilityInputAndKey(t *testing.T) {
	backend := &prepareTestBackend{testWriteBackend: &testWriteBackend{available: true}}
	config := writeTestConfig(backend.testWriteBackend)
	config.Backend = backend
	preparer, err := NewWritePreparer(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ caller, args, code string }{
		{"reader", `{"id":9007199254740993}`, "NOT_FOUND"},
		{"writer", `{"id":"invalid"}`, "BAD_USER_INPUT"},
		{"writer", `{"id":9007199254740993,"appKey":"different"}`, "CONFLICT"},
	} {
		attempt, failures := preparer.Prepare(t.Context(), tc.caller, "write_note", json.RawMessage(tc.args), map[string]any{"appKey": "approved"})
		if attempt.Tool != "" || len(failures) != 1 || failures[0].Extensions["code"] != tc.code {
			t.Fatalf("preparation attempt=%+v failures=%+v, want %s", attempt, failures, tc.code)
		}
	}
	if backend.prepares != 0 {
		t.Fatalf("invalid requests reached preflight backend %d times", backend.prepares)
	}
	attempt, failures := preparer.Prepare(t.Context(), "writer", "write_note", json.RawMessage(`{"id":9007199254740993}`), map[string]any{"appKey": "approved"})
	if len(failures) != 0 || attempt.Tool != "write_note" || attempt.IdempotencyKey != "approved" || string(attempt.Arguments) != `{"id":9007199254740993}` ||
		backend.prepares != 1 || backend.calls.Load() != 0 {
		t.Fatalf("preparation attempt=%+v arguments=%s failures=%+v prepares=%d writes=%d", attempt, attempt.Arguments, failures, backend.prepares, backend.calls.Load())
	}
}
