package clientmanifest

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestGeneratedListManifestUsesContinuation(t *testing.T) {
	compilation := shapeCompilation()
	compilation.Contract.GraphQLABIVersion = ir.KeysetGraphQLABIVersion
	compilation.Contract.Models[0].Operations = []ir.Operation{ir.OperationFindMany}
	compilation.Contract.Models[0].Limits = ir.LimitContractIR{DefaultPageSize: 10, MaxPageSize: 10}
	sdl := strings.Replace(shapeSDL, "posts(cursor: PostWhereUniqueInput): [Post!]!", "posts(first: Int = 9, after: String): PostListPage!", 1)
	sdl += "\ntype PostListPage { items: [Post!]! next: String }\n"
	manifest, err := Build(compilation, "contract", sdl)
	if err != nil {
		t.Fatal(err)
	}
	root := manifest.Roots["posts"]
	if manifest.FormatVersion != ir.PageClientManifestVersion || root.Kind != RootGenerated || root.Shape != ShapeObject ||
		root.Result == nil || root.Result.Name != "PostListPage" || root.Pagination == nil || root.Pagination.SizeArgument != "first" {
		t.Fatalf("generated root = %+v, manifest format = %d", root, manifest.FormatVersion)
	}
	items := manifest.Types["PostListPage"].Fields["items"]
	if items.MaxItems != 9 || items.Element == nil || items.Element.Kind != ir.GraphQLTypeModel || items.Element.Name != "Post" {
		t.Fatalf("page items = %+v", items)
	}
}
