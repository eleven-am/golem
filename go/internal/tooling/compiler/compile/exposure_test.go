package compile

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqloperation "github.com/eleven-am/golem/go/internal/graphql/operation"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/clientmanifest"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestModelExposureNormalizesPublicAndMCPSelections(t *testing.T) {
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](
		golem.GraphQLOperations(golem.GraphQLFindMany, golem.GraphQLDelete),
		golem.MCP(golem.MCPConfigure(golem.MCPFindMany, `+fixtureMCPMetadata("List notes", true)+`), golem.MCPConfigure(golem.MCPDelete, `+fixtureMCPMetadata("Delete note", false)+`)),
	))
}

func (Private) GolemModel() golem.ModelSpec[Private] {
	return golem.DefineModel(golem.Expose[Private](golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find private record", true)+`))))
}

func (Defaulted) GolemModel() golem.ModelSpec[Defaulted] {
	return golem.DefineModel(golem.Expose[Defaulted](golem.ExposeGraphQL(), golem.MCP(golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find record", true)+`), golem.MCPConfigure(golem.MCPFindMany, `+fixtureMCPMetadata("List records", true)+`), golem.MCPConfigure(golem.MCPCreate, `+fixtureMCPMetadata("Create record", false)+`), golem.MCPConfigure(golem.MCPUpdate, `+fixtureMCPMetadata("Update record", false)+`))))
}

func (Related) GolemModel() golem.ModelSpec[Related] {
	return golem.DefineModel(golem.Expose[Related](golem.GraphQLOperations()))
}
`, "Private", "Defaulted", "Related", "Legacy")
	before := requireExposureCompilation(t, config)
	contracts := make(map[string]ir.ModelContractIR)
	for _, contract := range before.Compilation.Contract.Models {
		contracts[contract.GraphQLName] = contract
	}
	mcp := make(map[ir.ModelID][]ir.Operation)
	for _, model := range before.MCPModels {
		mcp[model.ModelID] = model.Operations
	}
	for name, expected := range map[string][]ir.Operation{
		"Note":      {ir.OperationDelete, ir.OperationFindMany},
		"Private":   {ir.OperationFindOne},
		"Defaulted": {ir.OperationCreate, ir.OperationFindMany, ir.OperationFindOne, ir.OperationUpdate},
	} {
		if got := mcp[contracts[name].ModelID]; !reflect.DeepEqual(got, expected) {
			t.Errorf("%s MCP operations = %v, want %v", name, got, expected)
		}
	}
	if len(mcp) != 3 || contracts["Private"].Exposed || len(contracts["Private"].Operations) != 0 ||
		!contracts["Related"].Exposed || len(contracts["Related"].Operations) != 0 ||
		!contracts["Legacy"].Exposed || len(contracts["Legacy"].Operations) == 0 ||
		!reflect.DeepEqual(contracts["Legacy"].Operations, contracts["Defaulted"].Operations) {
		t.Fatalf("public projections = %#v, MCP selections = %#v", contracts, mcp)
	}

	schema, err := graphqlschema.Build(*before.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Private", "private(", "privates(", "createNote("} {
		if strings.Contains(schema.SDL, name) {
			t.Errorf("public SDL exposes %s", name)
		}
	}
	client, err := clientmanifest.Build(*before.Compilation, before.ContractFingerprint, schema.SDL)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := client.Models["Private"]; found {
		t.Fatal("private model appeared in public client manifest")
	}
	if _, found := client.Roots["private"]; found {
		t.Fatal("private root appeared in public client manifest")
	}
	compiler, err := graphqloperation.New(*before.Compilation, graphqloperation.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parser.ParseQuery(&ast.Source{Input: "{ alias: private { id } }"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(doc, doc.Operations[0], nil); err == nil {
		t.Fatal("public operation compiler accepted a private root alias")
	}

	replaceExposureFixtureSource(t, config.Dir, `golem.MCP(golem.MCPConfigure(golem.MCPFindMany, `+fixtureMCPMetadata("List notes", true)+`), golem.MCPConfigure(golem.MCPDelete, `+fixtureMCPMetadata("Delete note", false)+`)),`, `golem.MCP(golem.MCPOperations(golem.MCPUpdate), golem.MCPConfigure(golem.MCPUpdate, `+fixtureMCPMetadata("Update note", false)+`)),`)
	after := requireExposureCompilation(t, config)
	if before.ModelFingerprint != after.ModelFingerprint || before.ContractFingerprint != after.ContractFingerprint {
		t.Fatal("an MCP-only declaration change changed model or public contract identity")
	}
	for _, model := range after.MCPModels {
		if model.ModelID == contracts["Note"].ModelID {
			if !reflect.DeepEqual(model.Operations, []ir.Operation{ir.OperationUpdate}) {
				t.Fatalf("MCP override = %v, want only update", model.Operations)
			}
			return
		}
	}
	t.Fatal("Note MCP exposure was lost")
}

func TestMCPInheritsOnlyAvailablePublicOperations(t *testing.T) {
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](
		golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLCreate, golem.GraphQLUpdate, golem.GraphQLUpsert, golem.GraphQLUpdateMany),
		golem.MCP(golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find note", true)+`), golem.MCPConfigure(golem.MCPCreate, `+fixtureMCPMetadata("Create note", false)+`)),
	))
}

func (Versioned) GolemModel() golem.ModelSpec[Versioned] {
	return golem.DefineModel(golem.OptimisticConcurrency(Versioneds.Token), golem.Expose[Versioned](
		golem.GraphQLOperations(golem.GraphQLFindMany, golem.GraphQLUpdateMany, golem.GraphQLDeleteMany),
		golem.MCP(golem.MCPConfigure(golem.MCPFindMany, `+fixtureMCPMetadata("List versioned records", true)+`)),
	))
}
`, "Versioned")
	replaceExposureFixtureSource(t, config.Dir, "ID int64 `db:\"id\" golem:\"pk\"`", "ID int64 `db:\"id\" golem:\"pk;immutable\"`")
	replaceExposureFixtureSource(t, config.Dir, "model;table=versioneds\"`\n\tID int64 `db:\"id\" golem:\"pk\"`", "model;table=versioneds\"`\n\tID int64 `db:\"id\" golem:\"pk\"`\n\tToken int64 `db:\"token\"`")
	result := requireExposureCompilation(t, config)
	mcp := make(map[ir.ModelID][]ir.Operation)
	for _, model := range result.MCPModels {
		mcp[model.ModelID] = model.Operations
	}
	expected := map[string][]ir.Operation{
		"Note":      {ir.OperationCreate, ir.OperationFindOne},
		"Versioned": {ir.OperationFindMany},
	}
	for _, contract := range result.Compilation.Contract.Models {
		if got, want := mcp[contract.ModelID], expected[contract.GraphQLName]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s inherited %v, want %v", contract.GraphQLName, got, want)
		}
	}
	schema, err := graphqlschema.Build(*result.Compilation)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"updateNote(", "upsertNote(", "updateManyNotes(", "updateManyVersioneds(", "deleteManyVersioneds("} {
		if strings.Contains(schema.SDL, name) {
			t.Errorf("public SDL exposes unavailable operation %s", name)
		}
	}
}

func TestMCPExplicitOperationsRejectUnavailableShapes(t *testing.T) {
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.MCP(golem.MCPOperations(
		golem.MCPAggregate, golem.MCPUpdate,
	))))
}
`)
	replaceExposureFixtureSource(t, config.Dir, "ID int64 `db:\"id\" golem:\"pk\"`", "ID int64 `db:\"id\" golem:\"pk;immutable\"`")
	result := Compile(context.Background(), config)
	messages := make([]string, 0, len(result.Diagnostics))
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code != "P14_MCP_OPERATION_UNAVAILABLE" || diagnostic.Primary.StartLine == 0 {
			t.Fatalf("unexpected or unlocated diagnostic: %#v", diagnostic)
		}
		messages = append(messages, diagnostic.Message)
	}
	want := []string{"model Note operation aggregate requires Analytics", "model Note operation update has no client-writable update fields"}
	if result.Compilation != nil || len(result.MCPModels) != 0 || !reflect.DeepEqual(messages, want) {
		t.Fatalf("unavailable operation diagnostics = %#v", result.Diagnostics)
	}
}

func TestMCPProjectionExtractsTypedDefaultsAndOverrides(t *testing.T) {
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.MCP(
		golem.MCPOperations(golem.MCPFindOne, golem.MCPFindMany),
		golem.MCPSelect(Notes.All().Except(Notes.Secret), Notes.Project.Select(Projects.All())),
		golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find note", true)+`),
		golem.MCPConfigure(golem.MCPFindMany, `+fixtureMCPMetadata("List notes", true)+`, golem.MaxItems(2), golem.MCPSelect(Notes.ID)),
	)))
}
`, "Project")
	fields := "Secret string `db:\"secret\"`\n	ProjectID int64 `db:\"project_id\"`\n	Project *Project `db:\"-\" golem:\"relation=belongs_to;fields=project_id;references=id\"`"
	replaceExposureFixtureSource(t, config.Dir, "ID int64 `db:\"id\" golem:\"pk\"`", "ID int64 `db:\"id\" golem:\"pk\"`\n	"+fields)
	before := requireExposureCompilation(t, config)
	if len(before.MCPModels) != 1 {
		t.Fatalf("model exposure = %#v", before.MCPModels)
	}
	exposure := before.MCPModels[0]
	if len(exposure.DefaultSelection) != 2 || !exposure.DefaultSelection[0].All || len(exposure.DefaultSelection[0].Except) != 1 ||
		len(exposure.DefaultSelection[1].Children) != 1 || !exposure.DefaultSelection[1].Children[0].All {
		t.Fatalf("model selection = %#v", exposure.DefaultSelection)
	}
	fieldsSelected, err := projection.CompileModelProjection(*before.Compilation, exposure.ModelID, exposure.DefaultSelection, nil)
	if err != nil {
		t.Fatal(err)
	}
	author := fieldsSelected[len(fieldsSelected)-1].(*ast.Field)
	if author.Name != "project" || len(author.SelectionSet) != 1 || author.SelectionSet[0].(*ast.Field).Name != "id" {
		t.Fatalf("project selection = %#v", author)
	}
	if len(exposure.Configurations) != 2 || exposure.Configurations[0].Operation != ir.OperationFindMany ||
		exposure.Configurations[0].MaxItems != 2 || len(exposure.Configurations[0].Selection) != 1 {
		t.Fatalf("operation configuration = %#v", exposure.Configurations)
	}

	replaceExposureFixtureSource(t, config.Dir, "golem.MaxItems(2)", "golem.MaxItems(3)")
	after := requireExposureCompilation(t, config)
	if after.MCPModels[0].Configurations[0].MaxItems != 3 || before.ModelFingerprint != after.ModelFingerprint || before.ContractFingerprint != after.ContractFingerprint {
		t.Fatalf("MCP projection change altered schema identity or did not update configuration: %#v", after.MCPModels)
	}

	replaceExposureFixtureSource(t, config.Dir, "golem.MCPSelect(Notes.ID)", "golem.MCPSelect(Notes.Secret)")
	invalid := Compile(context.Background(), config)
	if len(invalid.Diagnostics) != 1 || invalid.Diagnostics[0].Code != "P14_MCP_SELECT" ||
		!strings.Contains(invalid.Diagnostics[0].Message, "excluded") || invalid.Diagnostics[0].Primary.StartLine == 0 {
		t.Fatalf("override excluding the model ceiling: %#v", invalid.Diagnostics)
	}
}

func TestMCPProjectionRejectsUnboundHandlesAndUnselectedOperation(t *testing.T) {
	config := modelExposureFixture(t, `
func selected() golem.AllColumns[Note] { return Notes.All() }

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.MCP(
		golem.MCPOperations(golem.MCPFindOne),
		golem.MCPSelect(selected()),
		golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find note", true)+`),
	)))
}
`)
	result := Compile(context.Background(), config)
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "P14_MCP_SELECT_FIELD" {
		t.Fatalf("helper selection diagnostics = %#v", result.Diagnostics)
	}
	replaceExposureFixtureSource(t, config.Dir, "golem.MCPSelect(selected())", "golem.MCPConfigure(golem.MCPFindMany, golem.MCPSelect(Notes.ID))")
	result = Compile(context.Background(), config)
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "P14_MCP_CONFIGURE_UNAVAILABLE" {
		t.Fatalf("unselected operation diagnostics = %#v", result.Diagnostics)
	}
}

func TestModelExposureRejectsConflictingDeclarations(t *testing.T) {
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.ExposeGraphQL(), golem.GraphQLOperations()))
}

func (Private) GolemModel() golem.ModelSpec[Private] {
	return golem.DefineModel(golem.Expose[Private](golem.MCP()))
}

func (Defaulted) GolemModel() golem.ModelSpec[Defaulted] {
	return golem.DefineModel(golem.GraphQL[Defaulted](), golem.Expose[Defaulted](golem.ExposeGraphQL()))
}

func (Related) GolemModel() golem.ModelSpec[Related] {
	return golem.DefineModel(golem.Expose[Related](golem.ExposeGraphQL()), golem.Expose[Related](golem.ExposeGraphQL()))
}

func (Legacy) GolemModel() golem.ModelSpec[Legacy] {
	return golem.DefineModel(golem.Expose[Legacy](golem.ExposeGraphQL()), golem.GraphQL[Legacy]())
}

func (Repeated) GolemModel() golem.ModelSpec[Repeated] {
	return golem.DefineModel(golem.Expose[Repeated](golem.MCP(
		"tool_name", golem.MCPOperations(golem.MCPFindOne, golem.MCPFindOne), golem.MCPOperations(golem.MCPFindMany),
	)))
}
`, "Private", "Defaulted", "Related", "Legacy", "Repeated")
	result := Compile(context.Background(), config)
	counts := make(map[string]int)
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Primary.StartLine == 0 {
			t.Errorf("diagnostic lacks source location: %#v", diagnostic)
		}
		counts[diagnostic.Code]++
	}
	want := map[string]int{
		"P14_EXPOSE_GRAPHQL_CONFLICT":  1,
		"P14_MCP_INHERITANCE":          1,
		"P14_EXPOSE_GRAPHQL_LEGACY":    2,
		"P14_EXPOSE_DUPLICATE":         1,
		"P14_MCP_OPTION":               1,
		"P14_MCP_OPERATION_DUPLICATE":  1,
		"P14_MCP_OPERATIONS_DUPLICATE": 1,
	}
	if result.Compilation != nil || len(result.MCPModels) != 0 || !reflect.DeepEqual(counts, want) {
		t.Fatalf("diagnostics = %#v, want counts %v", result.Diagnostics, want)
	}
}

func TestPublicRelationCannotExposeMCPOnlyModel(t *testing.T) {
	config := modelExposureFixture(t, `
func (Private) GolemModel() golem.ModelSpec[Private] {
	return golem.DefineModel(golem.Expose[Private](golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find private record", true)+`))))
}
`, "Private")
	relation := "PrivateID int64 `db:\"private_id\"`\n\tPrivate *Private `db:\"-\" golem:\"relation=belongs_to;fields=private_id;references=id\"`"
	replaceExposureFixtureSource(t, config.Dir, "ID int64 `db:\"id\" golem:\"pk\"`", "ID int64 `db:\"id\" golem:\"pk\"`\n\t"+relation)
	result := Compile(context.Background(), config)
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "P14_MCP_ONLY_RELATION" || result.Diagnostics[0].Primary.StartLine == 0 {
		t.Fatalf("public relation diagnostics = %#v", result.Diagnostics)
	}
	replaceExposureFixtureSource(t, config.Dir, "references=id\"", "references=id;internal\"")
	requireExposureCompilation(t, config)
}

func modelExposureFixture(t *testing.T, methods string, names ...string) Config {
	t.Helper()
	var declarations strings.Builder
	var registrations strings.Builder
	for _, name := range names {
		declarations.WriteString("\ntype " + name + " struct {\n\t_ struct{} `golem:\"model;table=" + strings.ToLower(name) + "s\"`\n\tID int64 `db:\"id\" golem:\"pk\"`\n}\n")
		registrations.WriteString("\tgolem.Model[" + name + "](schema)\n")
	}
	config := Config{Dir: writeSurfaceRetryFixture(t, declarations.String()+methods), Pattern: "."}
	replaceExposureFixtureSource(t, config.Dir, "\tgolem.Providers", registrations.String()+"\tgolem.Providers")
	return config
}

func replaceExposureFixtureSource(t *testing.T, dir, old, updated string) {
	t.Helper()
	path := filepath.Join(dir, "schema.go")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), old) {
		t.Fatalf("missing fixture text %q", old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(source), old, updated, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireExposureCompilation(t *testing.T, config Config) Result {
	t.Helper()
	result := Compile(context.Background(), config)
	if result.Compilation == nil || len(result.Diagnostics) != 0 {
		t.Fatalf("model exposure compilation diagnostics = %#v", result.Diagnostics)
	}
	return result
}
