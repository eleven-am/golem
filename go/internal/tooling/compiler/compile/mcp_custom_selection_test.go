package compile

import (
	"context"
	"slices"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
)

var customNoteSelectionFixture = `
type SelectedNoteArgs struct{}

// SelectedNotes returns notes available to the caller.
func SelectedNotes(context.Context, *Caller[string], SelectedNoteArgs) ([]golem.Row[Note], error) {
	return nil, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Query(operations, "selectedNotes", SelectedNotes, golem.MaxItems(10), golem.MCP(), ` + fixtureMCPMetadata("List selected notes", true) + ` SELECTION)
}
`

func TestMCPCustomModelResultRequiresTypedSelection(t *testing.T) {
	config := modelExposureFixture(t, customNoteSelectionFixture)
	replaceExposureFixtureSource(t, config.Dir, " SELECTION", "")
	result := Compile(context.Background(), config)
	if result.Compilation != nil || len(result.Diagnostics) != 1 ||
		result.Diagnostics[0].Code != "P14_CUSTOM_MCP_SELECT_REQUIRED" ||
		result.Diagnostics[0].Message != "MCP result requires an explicit selection for model Note" ||
		result.Diagnostics[0].Primary.StartLine == 0 {
		t.Fatalf("missing selection diagnostics = %#v", result.Diagnostics)
	}

	replaceExposureFixtureSource(t, config.Dir, fixtureMCPMetadata("List selected notes", true)+")", fixtureMCPMetadata("List selected notes", true)+", golem.MCPSelect(Notes.All()))")
	selected := requireExposureCompilation(t, config)
	if len(selected.MCPCustom) != 1 {
		t.Fatalf("MCP custom roots = %#v", selected.MCPCustom)
	}
}

func TestMCPCustomModelSelectionReachesPrivateRowsInNamedOutput(t *testing.T) {
	config := modelExposureFixture(t, `
type SelectedNoteArgs struct{}

// NoteResult contains a note the tool caller can read.
type NoteResult struct {
	// Note is the matching private note.
	Note golem.Row[Note]
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find private record", true)+`))))
}

// SelectedNote returns a private note to the caller.
func SelectedNote(context.Context, *Caller[string], SelectedNoteArgs) (NoteResult, error) {
	return NoteResult{}, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Output[NoteResult](operations, "NoteResult")
	golem.Query(operations, "selectedNote", SelectedNote, golem.MCP(), `+fixtureMCPMetadata("Read selected note", true)+`, golem.MCPSelect(Notes.ID))
}
`, "Other")
	result := requireExposureCompilation(t, config)
	if len(result.MCPCustom) != 1 || len(result.MCPCustom[0].Selections) != 1 ||
		len(result.MCPCustom[0].Selections[0].Fields) != 1 {
		t.Fatalf("nested custom model selection missing: %#v", result.MCPCustom)
	}
	for _, model := range result.Compilation.Contract.Models {
		if model.GraphQLName == "Note" && model.Exposed {
			t.Fatal("private Note became a public GraphQL type")
		}
	}
	replaceExposureFixtureSource(t, config.Dir, "golem.MCPSelect(Notes.ID)", "golem.MCPSelect(Others.ID)")
	bad := Compile(context.Background(), config)
	counts := make(map[string]int)
	for _, finding := range bad.Diagnostics {
		counts[finding.Code]++
	}
	if bad.Compilation != nil || len(bad.Diagnostics) != 2 || counts["P14_CUSTOM_MCP_SELECT_REQUIRED"] != 1 || counts["P14_CUSTOM_MCP_SELECT"] != 1 {
		t.Fatalf("wrong-model selection diagnostics = %#v", bad.Diagnostics)
	}
}

func TestMCPCustomResultFieldNarrowsEachOutputPath(t *testing.T) {
	config := modelExposureFixture(t, `
type SelectedNoteArgs struct{}

// NoteDetails carries the notes and related details.
type NoteDetails struct {
	// Secondary is the note shown in the related details.
	Secondary golem.Row[Note]
	// Comment provides context for the secondary note.
	Comment string
}

// NoteResult contains the primary note and its details.
type NoteResult struct {
	// Primary is the main note.
	Primary golem.Row[Note]
	// Details describes the related note.
	Details NoteDetails
	// InternalComment describes the result for operators.
	InternalComment string
	// Other is the separately tracked row.
	Other golem.Row[Other]
}

// SelectedNote returns the notes and related details.
func SelectedNote(context.Context, *Caller[string], SelectedNoteArgs) (NoteResult, error) {
	return NoteResult{}, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Output[NoteResult](operations, "NoteResult")
	golem.Output[NoteDetails](operations, "NoteDetails")
	golem.Query(operations, "selectedNote", SelectedNote, golem.MCP(), `+fixtureMCPMetadata("Read selected note", true)+`,
		golem.MCPResultField(func(o NoteResult) golem.Row[Note] { return o.Primary }, golem.MCPSelect(Notes.ID)),
		golem.MCPResultField(func(o NoteResult) NoteDetails { return o.Details },
			golem.MCPResultField(func(o NoteDetails) golem.Row[Note] { return o.Secondary }, golem.MCPSelect(Notes.Title)),
		),
	)
}
`, "Other")
	replaceExposureFixtureSource(t, config.Dir, "ID int64 `db:\"id\" golem:\"pk\"`\n}", "ID int64 `db:\"id\" golem:\"pk\"`\n\tTitle string `db:\"title\"`\n}")
	result := requireExposureCompilation(t, config)
	if len(result.MCPCustom) != 1 {
		t.Fatalf("MCP custom roots = %#v", result.MCPCustom)
	}
	tree, diagnostics := ResolveMCPCustomProjection(*result.Compilation, result.MCPCustom[0], result.MCPTypes)
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	var paths []string
	var collect func(node MCPCustomProjection, prefix string)
	collect = func(node MCPCustomProjection, prefix string) {
		for _, field := range node.Fields {
			paths = append(paths, prefix+field.Name)
			collect(field, prefix+field.Name+".")
		}
		for _, selection := range node.Model {
			paths = append(paths, prefix+selection.(*ast.Field).Name)
		}
	}
	collect(tree, "")
	want := []string{"details", "details.secondary", "details.secondary.title", "primary", "primary.id"}
	slices.Sort(paths)
	if !slices.Equal(paths, want) {
		t.Fatalf("resolved projection paths = %v, want %v", paths, want)
	}

	replaceExposureFixtureSource(t, config.Dir, "return o.Primary", "return golem.Row[Note]{}")
	bad := Compile(context.Background(), config)
	for _, finding := range bad.Diagnostics {
		if finding.Code == "P14_CUSTOM_MCP_SELECT" && finding.Message == "MCPResultField accessor must directly return one field on its output object parameter" && finding.Primary.StartLine != 0 {
			return
		}
	}
	t.Fatalf("invalid accessor diagnostics = %#v", bad.Diagnostics)
}
