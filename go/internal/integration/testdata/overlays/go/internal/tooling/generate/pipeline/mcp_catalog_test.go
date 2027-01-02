package pipeline

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/generate/publication"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

func TestRegisteredMCPDocumentBuildsCatalogOutsidePublicFingerprint(t *testing.T) {
	fixture := newKernelModeFixture(t)
	ctx := context.Background()
	request := fixture.request(nil)
	baseline, err := Analyze(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Replace(kernelModeSchema, "DECLARATION", "", 1) + `
func DefineOperations(operations *golem.Operations) {
	golem.MCPDocument(operations, "tools/list.graphql", "ListNotes", golem.MCPMetadata(golem.MCPToolMetadata{Title: "List notes", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false}))
}
`
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", source)
	writePipelineAcceptanceFile(t, fixture.root, "tools/list.graphql", "# Read the current user's note IDs.\nquery ListNotes($includeID: Boolean!) { notes { items { id @include(if: $includeID) } } }\n")
	result, err := Build(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.ContractFingerprint != baseline.contractFingerprint || result.ModelFingerprint != baseline.modelFingerprint {
		t.Fatal("document registration changed the public fingerprint")
	}
	var published catalog.DocumentCatalog
	for _, artifact := range result.Prospective.Artifacts {
		if artifact.Path == "app/"+mcpCatalogFilename {
			if err := json.Unmarshal(artifact.Content, &published); err != nil {
				t.Fatal(err)
			}
		}
	}
	if published.FormatVersion != catalog.DocumentCatalogFormatVersion || len(published.Tools) != 1 ||
		published.Tools[0].Name != "list_notes" || len(published.Tools[0].OutputSchema) == 0 {
		t.Fatalf("published MCP catalog = %#v", published)
	}
	input := published.Tools[0].InputSchema["properties"].(map[string]any)
	includeID, _ := input["includeID"].(map[string]any)
	if got := includeID["description"]; got != "Includes the conditional selection when true." {
		t.Fatalf("registered document directive variable description = %v", got)
	}
	check := publication.Request{ModuleDir: t.TempDir(), Prospective: result.Prospective, Mode: publication.ModePublish}
	preview, err := publication.Apply(ctx, check)
	if err == nil || len(preview.MCPReviews) != 1 {
		t.Fatalf("initial MCP publication should require review: %v", err)
	}
	check.AcceptMCP = preview.MCPReviews[0].Digest
	if _, err := publication.Apply(ctx, check); err != nil {
		t.Fatal(err)
	}
	check.Mode = publication.ModeCheck
	check.AcceptMCP = ""
	if _, err := publication.Apply(ctx, check); err != nil {
		t.Fatalf("check rejected the generated catalog: %v", err)
	}
	writePipelineAcceptanceFile(t, fixture.root, "tools/list.graphql", "# Read the current user's note IDs.\nquery ListNotes($includeID: Boolean!) { notes { items { noteID: id @include(if: $includeID) } } }\n")
	changed, err := Build(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if changed.ContractFingerprint != result.ContractFingerprint {
		t.Fatal("document alias changed the web contract fingerprint")
	}
	check.Prospective = changed.Prospective
	if _, err := publication.Apply(ctx, check); err == nil || !strings.Contains(err.Error(), "app/"+mcpCatalogFilename) {
		t.Fatalf("catalog drift check = %v", err)
	}
	writePipelineAcceptanceFile(t, fixture.root, "tools/list.graphql", "# Read note IDs.\nquery ListNotes { hiddenNotes { id } }\n")
	if _, err := Build(ctx, request); err == nil || !strings.Contains(err.Error(), "hiddenNotes") || !strings.Contains(err.Error(), "tools/list.graphql") {
		t.Fatalf("invalid reviewed document error = %v", err)
	}
}

func TestCatalogMatchesEquivalentGoAndDocumentDeclarations(t *testing.T) {
	fixture := newKernelModeFixture(t)
	ctx := context.Background()
	request := fixture.request(nil)
	const template = `
type CountNoteArgs struct{}

// CountNotes returns the number of notes visible to the caller.
func CountNotes(context.Context, *Caller[Principal], CountNoteArgs) (int32, error) {
	return 1, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Query(operations, "countNotes", CountNotes, golem.ExposeGraphQL() EXPOSURE)
	DOCUMENT
}
`
	source := strings.Replace(kernelModeSchema, "DECLARATION", "", 1) + template
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", strings.NewReplacer(
		" EXPOSURE", ", golem.MCP(), golem.MCPMetadata(golem.MCPToolMetadata{Title: \"Count notes\", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})", "DOCUMENT", "",
	).Replace(source))
	goCatalog := readCatalogFixture(t, ctx, request)

	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", strings.NewReplacer(
		" EXPOSURE", "", "DOCUMENT", `golem.MCPDocument(operations, "tools/count.graphql", "countNotes", golem.MCPMetadata(golem.MCPToolMetadata{Title: "Count notes", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false}))`,
	).Replace(source))
	writePipelineAcceptanceFile(t, fixture.root, "tools/count.graphql",
		"# CountNotes returns the number of notes visible to the caller.\nquery countNotes { countNotes }\n")
	documentCatalog := readCatalogFixture(t, ctx, request)
	if len(goCatalog.Tools) != 1 || !reflect.DeepEqual(goCatalog, documentCatalog) {
		t.Fatalf("Go catalog = %#v, document catalog = %#v", goCatalog, documentCatalog)
	}
}

func readCatalogFixture(t *testing.T, ctx context.Context, request Request) catalog.DocumentCatalog {
	t.Helper()
	analysis, err := Analyze(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := analysis.MCPCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var result catalog.DocumentCatalog
	if err := json.Unmarshal(serialized, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRegisteredMCPFlatResponseKeepsGraphQLContract(t *testing.T) {
	fixture := newKernelModeFixture(t)
	ctx := t.Context()
	request := fixture.request(nil)
	const template = `
// PersonView describes the signed-in person.
type PersonView struct {
	// ID identifies the person.
	ID string
	// DisplayName is the person's name as shown to the caller.
	DisplayName *string
}

type PersonArgs struct{}

// CurrentPerson returns the signed-in person.
func CurrentPerson(context.Context, *Caller[Principal], PersonArgs) (PersonView, error) {
	return PersonView{}, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.MCPDocument(operations, "tools/current_person.graphql", "CurrentPerson",
		RESPONSE_STARTgolem.MCPMetadata(golem.MCPToolMetadata{Title: "Current person", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})RESPONSE_END)
}
`
	source := strings.NewReplacer(
		"DECLARATION", "",
		"golem.Mutation(graphql, \"archiveNotes\", ArchiveNotes)", `
	golem.Output[PersonView](graphql, "PersonView")
	golem.Query(graphql, "currentPerson", CurrentPerson)`,
	).Replace(kernelModeSchema) + template
	writePipelineAcceptanceFile(t, fixture.root, "tools/current_person.graphql",
		"# Return the signed-in person.\nquery CurrentPerson { current_person: currentPerson { id displayName } }\n")
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", strings.NewReplacer("RESPONSE_START", "", "RESPONSE_END", "").Replace(source))
	baseline, err := Build(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	writePipelineAcceptanceFile(t, fixture.root, "app/schema.go", strings.NewReplacer("RESPONSE_START", "golem.MCPDocumentOptions(", "RESPONSE_END", ", golem.MCPFlatResponse(), golem.MCPReadComplexity(4_000_000), golem.MCPJSONWire())").Replace(source))
	projected, err := Build(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if projected.ContractFingerprint != baseline.ContractFingerprint || projected.ModelFingerprint != baseline.ModelFingerprint {
		t.Fatal("flat tool changed the public GraphQL schema identity")
	}
	catalogEntry := readCatalogFixture(t, ctx, request).Tools[0]
	properties := catalogEntry.OutputSchema["properties"].(map[string]any)
	if len(properties) != 2 || properties["id"] == nil || properties["displayName"] == nil || catalogEntry.FlatRoot != "current_person" || catalogEntry.ReadComplexity != 4_000_000 || !catalogEntry.JSONWire || properties["displayName"].(map[string]any)["x-golem-omit-null"] != true {
		t.Fatalf("flat output shape = %#v", catalogEntry.OutputSchema)
	}
	for _, artifact := range projected.Prospective.Artifacts {
		if artifact.Path == "app/zz_golem_mcp.gen.go" {
			if !strings.Contains(string(artifact.Content), `golemgraphql.NewGeneratedMCPRuntime`) {
				t.Fatal("generated MCP runtime omitted the compiled response key or read budget")
			}
			return
		}
	}
	t.Fatal("missing generated MCP executable")
}
