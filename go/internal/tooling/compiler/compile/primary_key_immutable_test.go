package compile

import (
	"strings"
	"testing"
)

func TestImmutablePrimaryKeyIsCreateOnlyInGraphQLInputs(t *testing.T) {
	_, sdl := compileNestedWritesFixture(t, "pkimmutable")
	if !strings.Contains(sdlDefinition(t, sdl, "TokenCreateInput"), "  code: String!\n") {
		t.Fatalf("TokenCreateInput lost its client-chosen key:\n%s", sdlDefinition(t, sdl, "TokenCreateInput"))
	}
	if update := sdlDefinition(t, sdl, "TokenUpdateInput"); strings.Contains(update, "code:") || !strings.Contains(update, "  label: StringUpdateOperationsInput\n") {
		t.Fatalf("TokenUpdateInput must omit an immutable key:\n%s", update)
	}
	if !strings.Contains(sdlDefinition(t, sdl, "BadgeUpdateInput"), "  code: StringUpdateOperationsInput\n") {
		t.Fatalf("a mutable key stays updatable:\n%s", sdlDefinition(t, sdl, "BadgeUpdateInput"))
	}
}
