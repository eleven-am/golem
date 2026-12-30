package compile

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestMCPInputNormalizesWritePhases(t *testing.T) {
	config := mcpInputFixture(t, `
		golem.MCPInput(Notes.ID, Notes.Title, Notes.Rank),
		golem.MCPConfigure(golem.MCPUpdate, golem.MCPInput(Notes.Title)),
`)
	result := requireExposureCompilation(t, config)
	fields := map[string]ir.FieldID{}
	for _, field := range result.Compilation.Model.Models[0].Fields {
		fields[field.GoName] = field.ID
	}
	want := []ModelMCPInput{
		{Operation: ir.OperationCreate, CreateFields: []ir.FieldID{fields["ID"], fields["Title"], fields["Rank"]}},
		{Operation: ir.OperationUpdate, UpdateFields: []ir.FieldID{fields["Title"]}},
		{Operation: ir.OperationUpdateMany, UpdateFields: []ir.FieldID{fields["Title"], fields["Rank"]}},
		{Operation: ir.OperationUpsert, CreateFields: []ir.FieldID{fields["ID"], fields["Title"], fields["Rank"]}, UpdateFields: []ir.FieldID{fields["Title"], fields["Rank"]}},
	}
	if len(result.MCPModels) != 1 || !reflect.DeepEqual(result.MCPModels[0].Inputs, want) {
		t.Fatalf("effective write inputs = %#v, want %#v", result.MCPModels, want)
	}

	replaceExposureFixtureSource(t, config.Dir, "golem.MCPInput(Notes.ID, Notes.Title, Notes.Rank),", "")
	replaceExposureFixtureSource(t, config.Dir, ", golem.MCPInput(Notes.Title)", "")
	unrestricted := requireExposureCompilation(t, config)
	if unrestricted.MCPModels[0].Inputs != nil {
		t.Fatalf("omitting MCPInput must leave input unrestricted: %#v", unrestricted.MCPModels[0].Inputs)
	}
	if result.ModelFingerprint != unrestricted.ModelFingerprint || result.ContractFingerprint != unrestricted.ContractFingerprint {
		t.Fatal("MCPInput changed a public or storage fingerprint")
	}
}

func TestMCPInputRejectsUnavailableFieldsAndWiderOverrides(t *testing.T) {
	for _, test := range []struct {
		name, options, code, message string
	}{
		{"required title", "golem.MCPConfigure(golem.MCPCreate, golem.MCPInput(Notes.ID)),", "P14_MCP_INPUT_REQUIRED", "title"},
		{"immutable update", "golem.MCPConfigure(golem.MCPUpdate, golem.MCPInput(Notes.ID)),", "P14_MCP_INPUT_FIELD", "not writable by MCP update"},
		{"hook-owned create", "golem.MCPConfigure(golem.MCPCreate, golem.MCPInput(Notes.ID, Notes.Title, Notes.Owner)),", "P14_MCP_INPUT_FIELD", "owner"},
		{"internal field", "golem.MCPInput(Notes.ID, Notes.Title, Notes.InternalCode),", "P14_MCP_INPUT_FIELD", "internalCode"},
		{"read operation", "golem.MCPConfigure(golem.MCPFindOne, golem.MCPInput(Notes.Title)),", "P14_MCP_INPUT_OPERATION", "no scalar write data"},
		{"wider override", "golem.MCPInput(Notes.ID, Notes.Title), golem.MCPConfigure(golem.MCPUpdate, golem.MCPInput(Notes.Rank)),", "P14_MCP_INPUT_CEILING", "rank"},
		{"empty update", "golem.MCPConfigure(golem.MCPUpdate, golem.MCPInput[Note]()),", "P14_MCP_INPUT_EMPTY_UPDATE", "at least one"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := Compile(context.Background(), mcpInputFixture(t, test.options))
			if result.Compilation != nil || len(result.Diagnostics) != 1 {
				t.Fatalf("expected one rejection, got %#v", result.Diagnostics)
			}
			diagnostic := result.Diagnostics[0]
			if diagnostic.Code != test.code || !strings.Contains(diagnostic.Message, test.message) || diagnostic.Primary.StartLine == 0 {
				t.Fatalf("wrong or unlocated diagnostic: %#v", diagnostic)
			}
		})
	}
}

func mcpInputFixture(t *testing.T, options string) Config {
	t.Helper()
	for _, op := range []struct {
		name, title string
		readOnly    bool
	}{
		{"FindOne", "Find note", true},
		{"Create", "Create note", false},
		{"Update", "Update note", false},
		{"UpdateMany", "Update notes", false},
		{"Upsert", "Upsert note", false},
	} {
		call := "golem.MCPConfigure(golem.MCP" + op.name
		metadata := fixtureMCPMetadata(op.title, op.readOnly)
		if strings.Contains(options, call+",") {
			options = strings.Replace(options, call+",", call+", "+metadata+",", 1)
		} else {
			options += call + ", " + metadata + "),\n"
		}
	}
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](
		golem.ExposeGraphQL(),
		golem.GraphQLHookOwned(Notes.Owner),
		golem.MCP(
			golem.MCPOperations(golem.MCPFindOne, golem.MCPCreate, golem.MCPUpdate, golem.MCPUpdateMany, golem.MCPUpsert),
`+options+`
		),
	))
}

func (Note) BeforeCreate(_ context.Context, request *NoteCreateRequest) error {
	return golem.SetCreate(request, Notes.Owner, "notebook")
}
`)
	const id = "ID int64 `db:\"id\" golem:\"pk\"`"
	fields := "ID int64 `db:\"id\" golem:\"pk;immutable\"`\n" +
		"Title string `db:\"title\"`\n" +
		"Owner string `db:\"owner\"`\n" +
		"Rank int32 `db:\"rank\" golem:\"default=0\"`\n" +
		"InternalCode int32 `db:\"internal_code\" golem:\"internal;default=0\"`"
	replaceExposureFixtureSource(t, config.Dir, id, fields)
	return config
}
