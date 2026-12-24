package compile

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

func compileNestedWritesFixture(t *testing.T, directory string) (Result, string) {
	t.Helper()
	result := Compile(context.Background(), Config{Dir: "testdata/" + directory, Pattern: ".", Root: "DefineSchema"})
	if len(result.Diagnostics) != 0 || result.Compilation == nil {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
	document, err := graphqlschema.Build(*result.Compilation)
	if err != nil {
		t.Fatalf("emit GraphQL schema: %v", err)
	}
	return result, document.SDL
}

func nestedWriteLevel(t *testing.T, compilation ir.CompilationIR, model, field string) ir.NestedWriteLevel {
	t.Helper()
	for _, declaration := range compilation.Model.Models {
		if declaration.Go.Name != model {
			continue
		}
		for _, candidate := range declaration.Fields {
			if candidate.GoName != field {
				continue
			}
			for _, contract := range compilation.Contract.Models {
				for _, fieldContract := range contract.Fields {
					if fieldContract.FieldID == candidate.ID {
						return fieldContract.NestedWrites
					}
				}
			}
		}
	}
	t.Fatalf("field %s.%s has no contract", model, field)
	return ""
}

func sdlDefinition(t *testing.T, sdl, name string) string {
	t.Helper()
	start := strings.Index(sdl, "input "+name+" ")
	if start < 0 {
		return ""
	}
	end := strings.Index(sdl[start:], "}")
	return sdl[start : start+end+1]
}

var userWithoutInput = regexp.MustCompile(`(?m)^input User\w*Without\w*`)

func TestNestedWritesDefaultsCloseTheReadableUserSubtree(t *testing.T) {
	result, sdl := compileNestedWritesFixture(t, "nestedwrites")
	for _, model := range []string{"Collection", "Tag"} {
		if got, want := sdlDefinition(t, sdl, model+"UserCreateRelationInput"), "input "+model+"UserCreateRelationInput @oneOf {\n  connect: UserWhereUniqueInput\n}"; got != want {
			t.Fatalf("%sUserCreateRelationInput = %q, want %q", model, got, want)
		}
		if !strings.Contains(sdlDefinition(t, sdl, model+"CreateInput"), "  user: "+model+"UserCreateRelationInput!\n") {
			t.Fatalf("%sCreateInput lost its required connect envelope:\n%s", model, sdlDefinition(t, sdl, model+"CreateInput"))
		}
		if strings.Contains(sdl, model+"UserUpdateRelationInput") {
			t.Fatalf("immutable %s.user gained an update envelope", model)
		}
	}
	if found := userWithoutInput.FindAllString(sdl, -1); len(found) != 0 {
		t.Fatalf("User nested inputs remain reachable: %v", found)
	}
	for _, closed := range []string{"UserCollectionsCreateRelationInput", "BookmarkHighlightsCreateRelationInput", "connectOrCreate"} {
		if strings.Contains(sdl, closed) {
			t.Fatalf("SDL still offers %s", closed)
		}
	}
	levels := map[string]ir.NestedWriteLevel{
		"Collection.User": ir.NestedConnect, "Tag.User": ir.NestedConnect, "Bookmark.User": ir.NestedConnect, "Highlight.Tag": ir.NestedConnect,
		"User.Collections": ir.NestedNone, "User.Highlights": ir.NestedNone, "Collection.Bookmarks": ir.NestedNone, "Bookmark.Highlights": ir.NestedNone,
	}
	for path, want := range levels {
		parts := strings.SplitN(path, ".", 2)
		if got := nestedWriteLevel(t, *result.Compilation, parts[0], parts[1]); got != want {
			t.Fatalf("%s level = %q, want %q", path, got, want)
		}
	}
}

func TestNestedWritesSchemaWideWriteRestoresTheFullSurface(t *testing.T) {
	_, sdl := compileNestedWritesFixture(t, "nestedwritesrestore")
	if got, want := sdlDefinition(t, sdl, "CollectionUserCreateRelationInput"), "input CollectionUserCreateRelationInput @oneOf {\n  create: UserCreateWithoutCollectionsInput\n  connect: UserWhereUniqueInput\n  connectOrCreate: UserConnectOrCreateWithoutCollectionsInput\n}"; got != want {
		t.Fatalf("CollectionUserCreateRelationInput = %q, want %q", got, want)
	}
	if len(userWithoutInput.FindAllString(sdl, -1)) == 0 || !strings.Contains(sdl, "input UserTagsCreateRelationInput") {
		t.Fatal("the restored User subtree is missing")
	}
}

func TestNestedWritesPrecedenceIsTagThenModelThenSchemaThenDefault(t *testing.T) {
	result, sdl := compileNestedWritesFixture(t, "nestedwritesprecedence")
	cases := []struct {
		model, field string
		want         ir.NestedWriteLevel
	}{
		{"Shelf", "Books", ir.NestedWrite},
		{"Shelf", "Labels", ir.NestedNone},
		{"Book", "Shelf", ir.NestedNone},
		{"Label", "Shelf", ir.NestedConnect},
	}
	for _, test := range cases {
		if got := nestedWriteLevel(t, *result.Compilation, test.model, test.field); got != test.want {
			t.Fatalf("%s.%s level = %q, want %q", test.model, test.field, got, test.want)
		}
	}
	if !strings.Contains(sdlDefinition(t, sdl, "ShelfBooksCreateRelationInput"), "  create: [BookCreateWithoutShelfInput!]\n") {
		t.Fatal("model-level write did not offer nested create")
	}
	if strings.Contains(sdl, "ShelfLabelsCreateRelationInput") {
		t.Fatal("tag nested=none still offers a relation input")
	}
	book := sdlDefinition(t, sdl, "BookCreateInput")
	if strings.Contains(book, "shelf:") || !strings.Contains(book, "  shelfID: UUID!\n") {
		t.Fatalf("a closed belongs_to must hand its key back to the scalar input:\n%s", book)
	}
	if got, want := sdlDefinition(t, sdl, "LabelShelfCreateRelationInput"), "input LabelShelfCreateRelationInput @oneOf {\n  connect: ShelfWhereUniqueInput\n}"; got != want {
		t.Fatalf("LabelShelfCreateRelationInput = %q, want %q", got, want)
	}
}

func TestNestedWritesTagRefusesAnUnexposedTarget(t *testing.T) {
	result := Compile(context.Background(), Config{Dir: "testdata/nestedwritesunexposed", Pattern: ".", Root: "DefineSchema"})
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "P5_NESTED_WRITES_TARGET_UNEXPOSED" && strings.Contains(diagnostic.Message, "Secret") {
			return
		}
	}
	t.Fatalf("diagnostics = %#v", result.Diagnostics)
}
