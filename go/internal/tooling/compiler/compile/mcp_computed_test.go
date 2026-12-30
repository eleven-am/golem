package compile

import (
	"context"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestMCPComputedSelectionFreezesArgumentsAndUsesExactType(t *testing.T) {
	config := modelExposureFixture(t, `
type ScoresArgs struct {
	False golem.InputValue[bool]
	Zero int32
	Null golem.InputValue[string]
	Omitted golem.InputValue[string]
}
type SimilarArgs ScoresArgs

func (Note) Scores(context.Context, golem.Row[Note], ScoresArgs) ([][]string, error) {
	return nil, nil
}

func (Note) DefineGraphQL(model *golem.GraphQLModel[Note]) {
	golem.ComputedField(model, "scores", golem.GraphQLList(golem.GraphQLList(golem.GraphQLString(), 3), 5), Note{}.Scores)
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.ExposeGraphQL(), golem.MCP(
		golem.MCPOperations(golem.MCPFindOne),
		golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{
			Title: "Find note", ReadOnlyHint: true, DestructiveHint: false,
			IdempotentHint: true, OpenWorldHint: false,
		})),
		golem.MCPSelect(Notes.All(), golem.MCPComputedField[Note, ScoresArgs]("scores").Select(ScoresArgs{
			False: golem.InputValueOf(false), Zero: 0, Null: golem.NullInputValue[string](),
		})),
	)))
}
`)
	result := requireExposureCompilation(t, config)
	model := result.MCPModels[0]
	selection, err := projection.CompileModelProjection(*result.Compilation, model.ModelID, model.DefaultSelection, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(selection) != 2 || selection[0].(*ast.Field).Name != "id" {
		t.Fatalf("computed selection and All expansion = %#v", selection)
	}
	field := selection[1].(*ast.Field)
	if field.Name != "scores" || len(field.Arguments) != 3 || field.Arguments.ForName("omitted") != nil {
		t.Fatalf("computed field = %#v", field)
	}
	for name, expected := range map[string]ast.Value{
		"false": {Kind: ast.BooleanValue, Raw: "false"},
		"zero":  {Kind: ast.IntValue, Raw: "0"},
		"null":  {Kind: ast.NullValue, Raw: "null"},
	} {
		got := field.Arguments.ForName(name)
		if got == nil || got.Value.Kind != expected.Kind || got.Value.Raw != expected.Raw {
			t.Errorf("argument %s = %#v, want %s", name, got, expected.Raw)
		}
	}
	replaceExposureFixtureSource(t, config.Dir, "Note, ScoresArgs](\"scores\").Select(ScoresArgs{", "Note, SimilarArgs](\"scores\").Select(SimilarArgs{")
	invalid := Compile(context.Background(), config)
	for _, finding := range invalid.Diagnostics {
		if finding.Code == "P14_MCP_COMPUTED_ARGUMENT" && strings.Contains(finding.Message, "exact resolver argument type") {
			return
		}
	}
	t.Fatalf("expected exact argument type error, got %#v", invalid.Diagnostics)
}
