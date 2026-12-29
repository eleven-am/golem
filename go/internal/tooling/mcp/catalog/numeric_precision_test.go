package catalog

import (
	"regexp"
	"testing"

	graphqlscalar "github.com/eleven-am/golem/go/internal/graphql/scalar"
)

func TestCatalogNumericPatternsMatchExecutorPrecision(t *testing.T) {
	const sdl = `scalar BigInt
scalar Decimal
type Query { exact(integer: BigInt!, decimal: Decimal!): Boolean! }`
	tool, err := CompileDocument(sdl, Document{
		SourceName:    "exact.graphql",
		OperationName: "Exact",
		Source:        "query Exact($integer: BigInt!, $decimal: Decimal!) { exact(integer: $integer, decimal: $decimal) }",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	props := tool.InputSchema["properties"].(map[string]JSONSchema)
	for _, test := range []struct {
		name    string
		accepts func(string) bool
		valid   []string
		invalid []string
	}{
		{
			name:    "integer",
			accepts: func(input string) bool { _, err := graphqlscalar.BigInt(input); return err == nil },
			valid: []string{"0", "1", "-1", "999999999999999999", "1000000000000000000",
				"9223372036854775806", "9223372036854775807", "-9223372036854775808"},
			invalid: []string{"9223372036854775808", "-9223372036854775809", "9223372036854775810",
				"9999999999999999999", "-9999999999999999999", "10000000000000000000",
				"", "01", "-0", "+1", "1.0", "1e2", "1\n"},
		},
		{
			name:    "decimal",
			accepts: func(input string) bool { _, err := graphqlscalar.Decimal(input); return err == nil },
			valid: []string{"0", "1", "-1", "999999999999999999", "-999999999999999999",
				"12345678901234567.1", "1.12345678901234567", "0.999999999999999999", "-0.000000000000000001"},
			invalid: []string{"1000000000000000000", "12345678901234567.12", "1.123456789012345678",
				"0.0000000000000000001", "", "01", "-0", "+1", "1.0", "1e2", ".1", "1.", "1\n"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			pattern, ok := props[test.name]["pattern"].(string)
			if !ok || props[test.name]["type"] != "string" {
				t.Fatalf("expected a string wire schema with a pattern, got %v", props[test.name])
			}
			expression := regexp.MustCompile(pattern)
			assert := func(input string, want bool) {
				t.Helper()
				if catalog, executor := expression.MatchString(input), test.accepts(input); catalog != want || executor != want {
					t.Errorf("%q accepted: catalog=%v executor=%v want=%v", input, catalog, executor, want)
				}
			}
			for _, input := range test.valid {
				assert(input, true)
			}
			for _, input := range test.invalid {
				assert(input, false)
			}
		})
	}
}
