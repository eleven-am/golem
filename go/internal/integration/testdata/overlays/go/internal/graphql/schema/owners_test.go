package schema_test

import (
	"context"
	"testing"

	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestBuildAssignsEveryTypeItsOwner(t *testing.T) {
	compiled := compile.Compile(context.Background(), compile.Config{Dir: "../../tooling/compiler/compile/testdata/social", Pattern: "."})
	if len(compiled.Diagnostics) != 0 || compiled.Compilation == nil {
		t.Fatalf("compile diagnostics = %#v", compiled.Diagnostics)
	}
	document, err := graphqlschema.Build(*compiled.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Post":           "Post",
		"PostWhereInput": "Post",
		"Query":          graphqlschema.OwnerOperations,
		"Mutation":       graphqlschema.OwnerOperations,
		"BatchPayload":   graphqlschema.OwnerOperations,
		"StringFilter":   graphqlschema.OwnerShared,
		"SortOrder":      graphqlschema.OwnerShared,
		"DateTime":       graphqlschema.OwnerShared,
	} {
		if got := document.TypeOwners[name]; got != want {
			t.Fatalf("owner of %s = %q, want %q", name, got, want)
		}
	}
	parsed, parseErr := parser.ParseSchema(&ast.Source{Name: "schema.graphqls", Input: document.SDL})
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	for _, definition := range parsed.Definitions {
		if document.TypeOwners[definition.Name] == "" {
			t.Fatalf("%s %s in the SDL has no owner", definition.Kind, definition.Name)
		}
	}
}
