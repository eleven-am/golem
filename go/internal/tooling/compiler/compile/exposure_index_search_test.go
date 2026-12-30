package compile

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/clientmanifest"
)

func TestExplicitGraphQLExposurePreservesIndexSearchOptions(t *testing.T) {
	models := []struct {
		name      string
		plural    string
		exposure  string
		hasSearch bool
	}{
		{"Searchable", "Searchables", "golem.Expose[Searchable](golem.GraphQLOperations(golem.GraphQLFindMany))", true},
		{"Suppressed", "Suppresseds", "golem.Expose[Suppressed](golem.GraphQLOperations(golem.GraphQLFindMany), golem.GraphQLWithoutIndexSearch())", false},
		{"Related", "Relateds", "golem.Expose[Related](golem.GraphQLOperations())", false},
		{"Private", "Privates", `golem.Expose[Private](golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, ` + fixtureMCPMetadata("Find private record", true) + `)))`, false},
	}
	var declarations, registrations strings.Builder
	const modelSource = `
type %[1]s struct {
	_ struct{} §golem:"model;table=%[4]s"§
	ID int64 §db:"id" golem:"pk"§
	Body string §db:"body"§
}

func (%[1]s) GolemModel() golem.ModelSpec[%[1]s] {
	return golem.DefineModel(
		%[3]s,
		golem.FullTextIndex("content", golem.FullTextField(%[2]s.Body, 1)),
		golem.SemanticIndex("meaning", "content", %[2]s.Body),
	)
}
`
	for _, model := range models {
		fmt.Fprintf(&declarations, modelSource, model.name, model.plural, model.exposure, strings.ToLower(model.plural))
		fmt.Fprintf(&registrations, "\tgolem.Model[%s](schema)\n", model.name)
	}
	directory := writeSurfaceRetryFixture(t, strings.ReplaceAll(declarations.String(), "§", "`"))
	replaceExposureFixtureSource(t, directory, "\tgolem.Providers", registrations.String()+"\tgolem.EmbeddingSpace(schema, \"content\", 3)\n\tgolem.Providers")
	result := requireExposureCompilation(t, Config{Dir: directory, Pattern: "."})
	schema, err := graphqlschema.Build(*result.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	client, err := clientmanifest.Build(*result.Compilation, result.ContractFingerprint, schema.SDL)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		for _, root := range []string{
			"textSearch" + model.plural + "ByContent",
			"search" + model.plural + "ByMeaning",
			"similar" + model.plural + "ByMeaning",
		} {
			_, clientExposed := client.Roots[root]
			if sdlExposed := strings.Contains(schema.SDL, root+"("); sdlExposed != model.hasSearch || clientExposed != model.hasSearch {
				t.Errorf("%s search root exposure: SDL=%t client=%t want=%t", root, sdlExposed, clientExposed, model.hasSearch)
			}
		}
	}
	for _, contract := range result.Compilation.Contract.Models {
		if contract.GraphQLName == "Searchable" && (len(contract.Operations) != 1 || contract.Operations[0] != ir.OperationFindMany) {
			t.Errorf("standard model operations=%v, want FindMany", contract.Operations)
		}
	}
}
