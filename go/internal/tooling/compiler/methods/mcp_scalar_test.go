package methods

import (
	"strings"
	"testing"

	graphqlscalar "github.com/eleven-am/golem/go/internal/graphql/scalar"
)

func TestMCPJSONLiteralChecksRuntimeEncodedSize(t *testing.T) {
	literal := `"` + strings.Repeat("<", 100_000) + `"`
	if _, err := graphqlscalar.JSON([]byte(literal), graphqlscalar.JSONLimits{}); err != nil {
		t.Fatalf("authored literal should be within the JSON size limit: %v", err)
	}
	if _, err := mcpGraphQLScalarLiteral("JSON", literal); err == nil || !strings.Contains(err.Error(), "JSON size limit") {
		t.Fatalf("expected runtime JSON encoding to exceed the limit, got %v", err)
	}
}

func TestMCPJSONLiteralRejectsDuplicateKeys(t *testing.T) {
	const literal = `{"outer":{"key":1,"key":2}}`
	if _, err := mcpGraphQLScalarLiteral("JSON", literal); err == nil || !strings.Contains(err.Error(), "keys must be unique") {
		t.Fatalf("expected duplicate key to be rejected, got %v", err)
	}
}

func TestMCPDateTimeLiteralPreservesCodecAcceptedYearBoundary(t *testing.T) {
	const literal = "0001-01-01T00:00:00+01:00"
	value, err := mcpGraphQLScalarLiteral("DateTime", literal)
	if err != nil || value == nil || value.Raw != literal {
		t.Fatalf("expected original DateTime literal, got %v, %v", value, err)
	}
}
