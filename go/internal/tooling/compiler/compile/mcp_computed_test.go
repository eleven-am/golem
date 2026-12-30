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

func TestMCPComputedScalarLiterals(t *testing.T) {
	config := modelExposureFixture(t, `
type DetailArgs struct {
	ID golem.UUID
	Amount golem.Decimal
	Date golem.Date
	Time golem.Time
	At time.Time
	Payload golem.JSON[any]
}

const detailID = "de305d54-75b4-431b-adb2-eb6b9e546014"
var dynamicDetailID = detailID

func (Note) Detail(context.Context, golem.Row[Note], DetailArgs) (string, error) {
	return "", nil
}

func (Note) DefineGraphQL(model *golem.GraphQLModel[Note]) {
	golem.ComputedField(model, "detail", golem.GraphQLString(), Note{}.Detail)
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.ExposeGraphQL(), golem.MCP(
		golem.MCPOperations(golem.MCPFindOne),
		golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{
			Title: "Find note", ReadOnlyHint: true, DestructiveHint: false,
			IdempotentHint: true, OpenWorldHint: false,
		})),
		golem.MCPSelect(golem.MCPComputedField[Note, DetailArgs]("detail").Select(DetailArgs{
			ID: golem.MCPScalar[golem.UUID](detailID),
			Amount: golem.MCPScalar[golem.Decimal]("1.25"),
			Date: golem.MCPScalar[golem.Date]("2026-12-30"),
			Time: golem.MCPScalar[golem.Time]("13:14:15"),
			At: golem.MCPScalar[time.Time]("2026-12-30T13:14:15+01:00"),
			Payload: golem.MCPScalar[golem.JSON[any]]("{\"large\":9223372036854775808123,\"precise\":1.0000000000000001}"),
		})),
	)))
}
`)
	replaceExposureFixtureSource(t, config.Dir, "\"context\"", "\"context\"\n\t\"time\"")
	result := requireExposureCompilation(t, config)
	model := result.MCPModels[0]
	fields, err := projection.CompileModelProjection(*result.Compilation, model.ModelID, model.DefaultSelection, nil)
	if err != nil {
		t.Fatal(err)
	}
	detail := fields[0].(*ast.Field)
	for name, want := range map[string]string{
		"id": "de305d54-75b4-431b-adb2-eb6b9e546014", "amount": "1.25",
		"date": "2026-12-30", "time": "13:14:15", "at": "2026-12-30T13:14:15+01:00",
	} {
		got := detail.Arguments.ForName(name)
		if got == nil || got.Value.Kind != ast.StringValue || got.Value.Raw != want {
			t.Errorf("scalar %s = %#v, want %q", name, got, want)
		}
	}
	if payload := detail.Arguments.ForName("payload").Value.String(); payload != "{large:9223372036854775808123,precise:1.0000000000000001}" {
		t.Fatalf("fixed JSON = %s", payload)
	}
	for _, test := range []struct {
		name, expression, diagnostic string
	}{
		{"invalid UUID", "\"bad-uuid\"", "MCPScalar UUID"},
		{"dynamic UUID", "dynamicDetailID", "MCPScalar requires a constant string"},
	} {
		t.Run(test.name, func(t *testing.T) {
			replaceExposureFixtureSource(t, config.Dir, "](detailID)", "]("+test.expression+")")
			t.Cleanup(func() { replaceExposureFixtureSource(t, config.Dir, "]("+test.expression+")", "](detailID)") })
			result := Compile(context.Background(), config)
			for _, finding := range result.Diagnostics {
				if finding.Code == "P14_MCP_COMPUTED_ARGUMENT" && strings.Contains(finding.Message, test.diagnostic) && !strings.Contains(finding.Message, "bad-uuid") {
					return
				}
			}
			t.Fatalf("expected scalar diagnostic, got %#v", result.Diagnostics)
		})
	}
}
