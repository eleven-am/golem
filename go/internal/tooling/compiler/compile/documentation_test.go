package compile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelDocumentationPreservesSchemaFingerprints(t *testing.T) {
	dir := writeSurfaceRetryFixture(t, "")
	config := Config{Dir: dir, Pattern: "."}
	before := Compile(context.Background(), config)
	if before.Compilation == nil {
		t.Fatalf("compile without docs: %#v", before.Diagnostics)
	}
	schemaPath := filepath.Join(dir, "schema.go")
	source, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	documented := strings.Replace(string(source), "type Note struct", "// Note is a saved message.\ntype Note struct", 1)
	if err := os.WriteFile(schemaPath, []byte(documented), 0o600); err != nil {
		t.Fatal(err)
	}
	after := Compile(context.Background(), config)
	if after.Compilation == nil {
		t.Fatalf("compile with docs: %#v", after.Diagnostics)
	}
	if before.ModelFingerprint != after.ModelFingerprint || before.ContractFingerprint != after.ContractFingerprint {
		t.Fatal("a doc-only edit changed a schema fingerprint")
	}
	for _, doc := range after.ModelDocumentation {
		if doc.Model == "Note" && doc.Field == "" && doc.Description == "Note is a saved message." {
			return
		}
	}
	t.Fatalf("Note description is missing: %#v", after.ModelDocumentation)
}

func TestGraphQLDescriptionsMapEnumsAndResolverComments(t *testing.T) {
	compiled := Compile(context.Background(), Config{Dir: "testdata/graphql_extensions", Pattern: "."})
	if compiled.Compilation == nil {
		t.Fatalf("compile: %#v", compiled.Diagnostics)
	}
	found := map[[3]string]string{}
	for _, doc := range GraphQLDescriptions(compiled, *compiled.Compilation) {
		found[[3]string{doc.Type, doc.Field, doc.Argument}] = doc.Text
	}
	for path, want := range map[[3]string]string{
		{"UserStatus", "", ""}:                 "UserStatus indicates whether an account is active.",
		{"UserStatus", "UserStatusActive", ""}: "UserStatusActive allows ordinary account access.",
		{"Query", "searchUsers", ""}:           "SearchUsers returns users matching the supplied filter.",
		{"Query", "searchUsers", "where"}:      "Where restricts the users included in the search.",
		{"Mutation", "importUsers", ""}:        "ImportUsers creates a user from imported data.",
		{"User", "greeting", "prefix"}:         "Prefix sets the opening text of the greeting.",
	} {
		if got := found[path]; got != want {
			t.Errorf("description %q = %q, want %q", path, got, want)
		}
	}
}
