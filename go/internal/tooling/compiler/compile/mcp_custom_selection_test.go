package compile

import (
	"context"
	"testing"
)

const customNoteSelectionFixture = `
type SelectedNoteArgs struct{}

// SelectedNotes returns notes available to the caller.
func SelectedNotes(context.Context, *Caller[string], SelectedNoteArgs) ([]golem.Row[Note], error) {
	return nil, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Query(operations, "selectedNotes", SelectedNotes, golem.MaxItems(10), golem.MCP() SELECTION)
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

	replaceExposureFixtureSource(t, config.Dir, "golem.MCP())", "golem.MCP(), golem.MCPSelect(Notes.All()))")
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
	return golem.DefineModel(golem.Expose[Note](golem.MCP(golem.MCPOperations(golem.MCPFindOne))))
}

// SelectedNote returns a private note to the caller.
func SelectedNote(context.Context, *Caller[string], SelectedNoteArgs) (NoteResult, error) {
	return NoteResult{}, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Output[NoteResult](operations, "NoteResult")
	golem.Query(operations, "selectedNote", SelectedNote, golem.MCP(), golem.MCPSelect(Notes.ID))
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
