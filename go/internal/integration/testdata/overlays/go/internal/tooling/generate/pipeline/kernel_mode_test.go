package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
)

const kernelModeSchema = `package app

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
)

type Principal struct{ ID string }

// Note stores content authored by an application user.
type Note struct {
	_      struct{} ` + "`golem:\"model;id=kernelmode.Note;table=notes\"`" + `
	// ID is the stable note identifier.
	ID     int64    ` + "`db:\"id\" golem:\"id=kernelmode.Note.ID;pk\"`" + `
	// Owner identifies the user who created the note.
	Owner  string   ` + "`db:\"owner\"`" + `
	// Body contains the note text.
	Body   string   ` + "`db:\"body\"`" + `
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(
		golem.GraphQL[Note](golem.GraphQLHookOwned(Notes.Owner)),
		golem.Subscriptions[Note](),
	)
}

func (Note) DefinePolicy(rules *golem.Rules[Note], principal Principal) {
	rules.CanRead(Notes.Owner.Eq(principal.ID))
	rules.CanCreate(Notes.Owner.Eq(principal.ID))
}

func (Note) BeforeCreate(ctx context.Context, request *NoteCreateRequest) error {
	return golem.SetCreate(request, Notes.Owner, golem.ActorFrom[Principal](ctx).ID)
}

type ArchiveArgs struct {
	Owner string ` + "`golem:\"graphql=owner\"`" + `
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "kernel_mode")
	DECLARATION
	golem.Actor[Principal](schema)
	golem.Model[Note](schema)
	golem.Providers(schema, golem.SQLite)
}

func DefineGraphQL(graphql *golem.GraphQLSchema) {
	golem.Mutation(graphql, "archiveNotes", ArchiveNotes)
}

func ArchiveNotes(context.Context, *Caller[Principal], ArchiveArgs) (int32, error) {
	return 0, nil
}
`

type kernelModeFixture struct {
	root string
}

func newKernelModeFixture(t *testing.T) kernelModeFixture {
	t.Helper()
	root := t.TempDir()
	writePipelineAcceptanceFile(t, root, "go.mod", fmt.Sprintf("module example.test/kernelmode\n\ngo 1.26\n\nrequire github.com/eleven-am/golem/go v0.0.0\nreplace github.com/eleven-am/golem/go => %s\n", moduleRoot(t)))
	writePipelineAcceptanceFile(t, root, "app/zz_golem_registry.gen.go", "package app\ntype Caller[P any] struct{}\n")
	fixture := kernelModeFixture{root: root}
	fixture.setMode(t, false)
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = root
	tidy.Env = append(os.Environ(), "GOWORK=off")
	if output, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("prepare module: %v\n%s", err, output)
	}
	return fixture
}

func (fixture kernelModeFixture) setMode(t *testing.T, kernel bool) {
	t.Helper()
	declaration := ""
	if kernel {
		declaration = "golem.WithoutGraphQL(schema)"
	}
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", strings.Replace(kernelModeSchema, "DECLARATION", declaration, 1))
}

func (fixture kernelModeFixture) request(cache *graphqlcodegen.ExecutableCache) Request {
	return Request{
		Compile:            compile.Config{Dir: filepath.Join(fixture.root, "app"), Pattern: ".", Root: "DefineSchema"},
		AppPackage:         modelcodegen.PackageSpec{ImportPath: "example.test/kernelmode/app", PackageName: "app", Directory: filepath.Join(fixture.root, "app")},
		Lowerers:           []physical.Lowerer{testproviders.SQLite()},
		Env:                []string{"GOWORK=off"},
		GraphQLExecutables: cache,
	}
}

func TestKernelModeRunsNoGQLGenAndEmitsNoGraphQLArtifacts(t *testing.T) {
	fixture := newKernelModeFixture(t)
	fixture.setMode(t, true)
	cache := &graphqlcodegen.ExecutableCache{}
	request := fixture.request(cache)
	result, err := Build(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	for _, artifact := range result.Prospective.Artifacts {
		if artifact.Kind == manifest.ArtifactGraphQLGo || artifact.Kind == manifest.ArtifactGraphQLSDL || artifact.Kind == manifest.ArtifactClientTS {
			t.Fatalf("kernel mode emitted GraphQL artifact %s (%s)", artifact.Path, artifact.Kind)
		}
		if bytes.Contains(artifact.Content, []byte("GraphQLConfig")) {
			t.Fatalf("kernel artifact %s references the GraphQL adapter", artifact.Path)
		}
	}
	if got := cache.Generations(); got != 0 {
		t.Fatalf("kernel-mode generations = %d, want 0", got)
	}

	fixture.setMode(t, false)
	graphqlCache := &graphqlcodegen.ExecutableCache{}
	graphqlResult, err := Build(context.Background(), fixture.request(graphqlCache))
	if err != nil {
		t.Fatal(err)
	}
	if got := graphqlCache.Generations(); got != 1 {
		t.Fatalf("GraphQL-mode generations = %d, want 1", got)
	}
	kinds := map[manifest.ArtifactKind]int{}
	for _, artifact := range graphqlResult.Prospective.Artifacts {
		kinds[artifact.Kind]++
	}
	if kinds[manifest.ArtifactGraphQLGo] != 9 || kinds[manifest.ArtifactGraphQLSDL] != 1 || kinds[manifest.ArtifactClientTS] != 1 {
		t.Fatalf("GraphQL-mode artifact kinds = %v", kinds)
	}
}

func TestKernelModeBuildsWithOnlyExplicitMCPExposure(t *testing.T) {
	t.Run("explicit kernel", func(t *testing.T) {
		assertOnlyMCPAppBuilds(t, "golem.WithoutGraphQL(schema)")
	})
	t.Run("inferred kernel", func(t *testing.T) {
		assertOnlyMCPAppBuilds(t, "")
	})
}

func assertOnlyMCPAppBuilds(t *testing.T, schemaOption string) {
	t.Helper()
	fixture := newKernelModeFixture(t)
	source := strings.Replace(kernelModeSchema, "DECLARATION", schemaOption, 1)
	source = strings.Replace(source, "golem.GraphQL[Note](golem.GraphQLHookOwned(Notes.Owner))",
		"golem.Expose[Note](golem.MCP(golem.MCPOperations(golem.MCPFindOne, golem.MCPCreate), golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{Title: \"Find a note\", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})), golem.MCPConfigure(golem.MCPCreate, golem.MCPMetadata(golem.MCPToolMetadata{Title: \"Create a note\", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: false}))))", 1)
	source, _, _ = strings.Cut(source, "func DefineGraphQL")
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", source)

	cache := &graphqlcodegen.ExecutableCache{}
	request := fixture.request(cache)
	analysis, err := Analyze(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.compiled.MCPModels) != 1 || len(analysis.compiled.MCPModels[0].Operations) != 2 {
		t.Fatalf("normalized MCP model operations = %#v", analysis.compiled.MCPModels)
	}
	private := analysis.mcpExposure
	if private == nil || !strings.Contains(private.schema.SDL, "note(") ||
		!strings.Contains(private.schema.SDL, "createNote(") || strings.Contains(private.schema.SDL, "type Subscription") {
		t.Fatalf("private execution schema does not contain only the selected operations: %#v", private)
	}
	result, err := analysis.Build(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.GraphQLSchema != nil || cache.Generations() != 0 ||
		len(result.Compilation.Contract.Models) != 1 || result.Compilation.Contract.Models[0].Exposed {
		t.Fatalf("all-MCP build published a public GraphQL surface: %#v", result.Compilation.Contract.Models)
	}
	registryGenerated := false
	for _, artifact := range result.Prospective.Artifacts {
		switch artifact.Kind {
		case manifest.ArtifactGraphQLGo, manifest.ArtifactGraphQLSDL, manifest.ArtifactClientTS:
			t.Fatalf("all-MCP kernel emitted GraphQL artifact %s", artifact.Path)
		case manifest.ArtifactRegistryGo:
			registryGenerated = true
		}
	}
	if !registryGenerated {
		t.Fatal("all-MCP kernel did not generate the Go registry")
	}
}

func TestExplicitEmptyMCPExposureBuildsNoPrivateSchema(t *testing.T) {
	fixture := newKernelModeFixture(t)
	source := strings.Replace(kernelModeSchema, "DECLARATION", "", 1)
	source = strings.Replace(source, "golem.GraphQL[Note](golem.GraphQLHookOwned(Notes.Owner))",
		"golem.Expose[Note](golem.MCP(golem.MCPOperations()))", 1)
	source, _, _ = strings.Cut(source, "func DefineGraphQL")
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", source)

	analysis, err := Analyze(context.Background(), fixture.request(nil))
	if err != nil {
		t.Fatal(err)
	}
	if analysis.mcpExposure != nil || analysis.graphqlSchema != nil ||
		len(analysis.compiled.MCPModels) != 1 || len(analysis.compiled.MCPModels[0].Operations) != 0 {
		t.Fatalf("explicit empty tool set yielded a private or public schema, or lost its selection")
	}
}

func TestKernelArtifactsAreByteIdenticalAcrossModesWithAFixedDigest(t *testing.T) {
	fixture := newKernelModeFixture(t)
	ctx := context.Background()
	graphqlAnalysis, err := Analyze(ctx, fixture.request(nil))
	if err != nil {
		t.Fatal(err)
	}
	fixture.setMode(t, true)
	kernelAnalysis, err := Analyze(ctx, fixture.request(nil))
	if err != nil {
		t.Fatal(err)
	}
	if graphqlAnalysis.graphqlSchema == nil || kernelAnalysis.graphqlSchema != nil {
		t.Fatalf("analysis modes graphql=%v kernel=%v", graphqlAnalysis.graphqlSchema != nil, kernelAnalysis.graphqlSchema != nil)
	}
	if kernelAnalysis.request.GraphQLExecutables != nil {
		t.Fatal("kernel-mode analysis allocated a GraphQL executable cache")
	}
	if graphqlAnalysis.modelFingerprint != kernelAnalysis.modelFingerprint || graphqlAnalysis.contractFingerprint != kernelAnalysis.contractFingerprint {
		t.Fatalf("fingerprints differ across modes: model %s/%s contract %s/%s", graphqlAnalysis.modelFingerprint, kernelAnalysis.modelFingerprint, graphqlAnalysis.contractFingerprint, kernelAnalysis.contractFingerprint)
	}
	if len(graphqlAnalysis.providers) != 1 || len(kernelAnalysis.providers) != 1 {
		t.Fatalf("providers = %d / %d", len(graphqlAnalysis.providers), len(kernelAnalysis.providers))
	}
	for index := range graphqlAnalysis.providers {
		left, right := graphqlAnalysis.providers[index], kernelAnalysis.providers[index]
		if left.Fingerprint != right.Fingerprint || left.SystemFingerprint != right.SystemFingerprint {
			t.Fatalf("provider fingerprints differ across modes: %#v / %#v", left, right)
		}
	}
	history := p8InitialSQLiteHistory(t, graphqlAnalysis.modelFingerprint, graphqlAnalysis.providers[0].Schema)
	graphqlDocuments, err := reviewedMigrationDocuments([]ReviewedMigration{history}, graphqlAnalysis.providers, graphqlAnalysis.compilation.Model, graphqlAnalysis.modelFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	kernelDocuments, err := reviewedMigrationDocuments([]ReviewedMigration{history}, kernelAnalysis.providers, kernelAnalysis.compilation.Model, kernelAnalysis.modelFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	for provider, document := range graphqlDocuments {
		if !bytes.Equal(document.manifest, kernelDocuments[provider].manifest) || !bytes.Equal(document.modelSnapshot, kernelDocuments[provider].modelSnapshot) {
			t.Fatalf("reviewed migration documents differ for %s", provider)
		}
	}

	digest := strings.Repeat("ab", 32)
	emit := func(analysis *Analysis) []manifest.Artifact {
		t.Helper()
		artifacts, err := emitArtifacts(analysis.compiled, analysis.request, analysis.compilation, analysis.entries, analysis.providers, graphqlDocuments, analysis.modelFingerprint, analysis.contractFingerprint, digest, analysis.generatorVersion, analysis.templateABI, analysis.graphqlSchema, false)
		if err != nil {
			t.Fatal(err)
		}
		return artifacts
	}
	graphqlArtifacts := emit(graphqlAnalysis)
	kernelArtifacts := emit(kernelAnalysis)
	var expected []manifest.Artifact
	removed := 0
	for _, artifact := range graphqlArtifacts {
		if artifact.Kind == manifest.ArtifactGraphQLGo || artifact.Kind == manifest.ArtifactGraphQLSDL || artifact.Kind == manifest.ArtifactClientTS {
			removed++
			continue
		}
		expected = append(expected, artifact)
	}
	if removed != 11 {
		t.Fatalf("GraphQL mode emitted %d GraphQL artifacts, want 11", removed)
	}
	if len(kernelArtifacts) != len(expected) {
		t.Fatalf("kernel artifacts = %d, want %d", len(kernelArtifacts), len(expected))
	}
	for index := range expected {
		left, right := expected[index], kernelArtifacts[index]
		if left.Path != right.Path || left.Kind != right.Kind || left.GeneratedHeader != right.GeneratedHeader || !bytes.Equal(left.Content, right.Content) {
			t.Fatalf("artifact %d differs across modes: %s (%s) / %s (%s)", index, left.Path, left.Kind, right.Path, right.Kind)
		}
	}
}

func TestKernelModeRejectsApplicationCodeThatReferencesTheGraphQLAdapter(t *testing.T) {
	fixture := newKernelModeFixture(t)
	fixture.setMode(t, true)
	writePipelineAcceptanceFile(t, fixture.root, "app/server.go", "package app\n\nfunc Serve(application *App[Principal]) error {\n\t_, err := application.GraphQL(GraphQLConfig[Principal]{})\n\treturn err\n}\n")
	_, err := Analyze(context.Background(), fixture.request(nil))
	var diagnostics *DiagnosticsError
	if !errors.As(err, &diagnostics) {
		t.Fatalf("error = %v", err)
	}
	for _, diagnostic := range diagnostics.Diagnostics {
		if diagnostic.Code == methods.TypeCheckCode && strings.Contains(diagnostic.Message, "GraphQL") && diagnostic.Primary.RelativeFile == "app/server.go" {
			return
		}
	}
	t.Fatalf("diagnostics = %#v", diagnostics.Diagnostics)
}

func TestKernelModeAllowsARequiredInternalFieldWhileGraphQLRefusesIt(t *testing.T) {
	fixture := newKernelModeFixture(t)
	write := func(kernel bool) {
		declaration := ""
		if kernel {
			declaration = "golem.WithoutGraphQL(schema)"
		}
		source := strings.Replace(kernelModeSchema, "DECLARATION", declaration, 1)
		source = strings.Replace(source, "	Body   string   `db:\"body\"`\n", "	Body   string   `db:\"body\"`\n	Secret string   `db:\"secret\" golem:\"internal\"`\n", 1)
		writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", source)
	}
	write(true)
	if _, err := Analyze(context.Background(), fixture.request(nil)); err != nil {
		t.Fatalf("kernel mode refused a required internal field: %v", err)
	}
	write(false)
	_, err := Analyze(context.Background(), fixture.request(nil))
	if err == nil || !strings.Contains(err.Error(), "P8_GRAPHQL_INTERNAL_CLIENT_REQUIRED") {
		t.Fatalf("GraphQL mode error = %v, want P8_GRAPHQL_INTERNAL_CLIENT_REQUIRED", err)
	}
}
