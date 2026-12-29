package clientmanifest

import (
	"bytes"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestEmitAttachesSDLDescriptionsWithoutChangingManifest(t *testing.T) {
	compilation := shapeCompilation()
	const contract = "unchanged-contract"
	documented := strings.NewReplacer(
		"type Post {", `"""
A post documents work.
The delimiter */ stays in prose.
"""
type Post {`,
		"  post(where:", "  \"Look up a post.\"\n  post(where:",
		"  posts(cursor:", "  \"Return posts.\"\n  posts(cursor:",
		"  updatePost: Post!", "  \"Update a post.\"\n  updatePost: Post!",
	).Replace(shapeSDL)

	plainSource, err := Emit(compilation, contract, shapeSDL)
	if err != nil {
		t.Fatal(err)
	}
	output, err := Emit(compilation, contract, documented)
	if err != nil {
		t.Fatal(err)
	}
	for _, attached := range []string{
		"    /**\n     * A post documents work.\n     * The delimiter *\\/ stays in prose.\n     */\n    \"Post\": {",
		"    /**\n     * Look up a post.\n     */\n    \"post\": {",
		"    /**\n     * Return posts.\n     */\n    \"posts\": {",
		"    /**\n     * Update a post.\n     */\n    \"updatePost\": {",
	} {
		if !bytes.Contains(output, []byte(attached)) {
			t.Errorf("missing attached JSDoc %q", attached)
		}
	}
	comments := regexp.MustCompile(`(?m)^    /\*\*\n(^     \*[^\n]*\n)*^     \*/\n`)
	if got := comments.ReplaceAll(output, nil); !bytes.Equal(got, plainSource) {
		t.Fatal("documented generated TypeScript changed outside JSDoc comments")
	}
	withDocs, err := Build(compilation, contract, documented)
	if err != nil {
		t.Fatal(err)
	}
	withoutDocs, err := Build(compilation, contract, shapeSDL)
	if err != nil {
		t.Fatal(err)
	}
	if withDocs.Contract != contract || !reflect.DeepEqual(withDocs, withoutDocs) {
		t.Fatal("documented SDL changed the manifest or its contract identity")
	}
}
