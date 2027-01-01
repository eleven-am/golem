package pagecontract

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestGeneratedKeysetPositionAndRequestBinding(t *testing.T) {
	request := KeysetRequest{Operation: "notes", Revision: "order-v1", Arguments: json.RawMessage(`{"first":2}`)}
	position := json.RawMessage(`[9007199254740993,null]`)
	token, err := EncodeKeyset(request, position)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeKeyset(request, token)
	if err != nil || string(got) != string(position) {
		t.Fatalf("position = %s, error = %v", got, err)
	}
	for _, changed := range []KeysetRequest{
		{Operation: "tasks", Revision: request.Revision, Arguments: request.Arguments},
		{Operation: request.Operation, Revision: "order-v2", Arguments: request.Arguments},
		{Operation: request.Operation, Revision: request.Revision, Arguments: json.RawMessage(`{"first":3}`)},
	} {
		if _, err := DecodeKeyset(changed, token); !errors.Is(err, ErrInvalidKeyset) {
			t.Fatalf("changed request admitted: %v", err)
		}
	}
	for _, invalid := range []string{"x" + token[1:], token + "=", strings.Repeat("x", 1<<14)} {
		if _, err := DecodeKeyset(request, invalid); !errors.Is(err, ErrInvalidKeyset) {
			t.Fatalf("invalid token admitted: %v", err)
		}
	}
}
