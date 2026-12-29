package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestModelPageUsesFirstCompleteNonNullKey(t *testing.T) {
	const sdl = `input Pair { regionCode: String!, localKey: ID! }
input Selector { byID: ID, byOptional: ID, byPair: Pair, byCode: String }
type Row { id: ID!, optional: ID, regionCode: String!, localKey: ID!, code: String! }
type Query { rows(cursor: Selector, skip: Int, take: Int): [Row!]! }`
	schema, err := parser.ParseSchema(&ast.Source{Input: sdl})
	if err != nil {
		t.Fatal(err)
	}
	root := schema.Definitions.ForName("Query").Fields.ForName("rows")
	logical := ir.ModelDeclIR{
		PrimaryKey: &ir.KeyIR{ID: "primary"},
		Uniques:    []ir.KeyIR{{ID: "nullable"}, {ID: "compound"}, {ID: "simple"}},
		Fields: []ir.FieldIR{
			{ID: "id", Scalar: &ir.ScalarFieldIR{}},
			{ID: "optional", Scalar: &ir.ScalarFieldIR{Nullable: true}},
			{ID: "region", Scalar: &ir.ScalarFieldIR{}},
			{ID: "local", Scalar: &ir.ScalarFieldIR{}},
			{ID: "code", Scalar: &ir.ScalarFieldIR{}},
		},
	}
	model := ir.ModelContractIR{
		Selectors: []ir.SelectorContractIR{
			{KeyID: "simple", Name: "byCode", Fields: []ir.FieldID{"code"}},
			{KeyID: "compound", Name: "byPair", Fields: []ir.FieldID{"region", "local"}},
			{KeyID: "primary", Name: "byID", Fields: []ir.FieldID{"id"}},
			{KeyID: "nullable", Name: "byOptional", Fields: []ir.FieldID{"optional"}},
		},
		Fields: []ir.FieldContractIR{
			{FieldID: "id", GraphQLName: "id"}, {FieldID: "optional", GraphQLName: "optional"},
			{FieldID: "region", GraphQLName: "regionCode"}, {FieldID: "local", GraphQLName: "localKey"},
			{FieldID: "code", GraphQLName: "code"},
		},
	}
	selection := ast.SelectionSet{
		&ast.Field{Name: "optional"}, &ast.Field{Name: "regionCode", Alias: "region"},
		&ast.Field{Name: "localKey"}, &ast.Field{Name: "code"},
	}
	page, err := modelPage(logical, model, schema, root, selection, 10)
	want := []catalog.PageField{{Output: "region", Input: "regionCode"}, {Output: "localKey", Input: "localKey"}}
	if err != nil || page.Key != "byPair" || !slices.Equal(page.Fields, want) {
		t.Fatalf("compound page = %#v, error = %v", page, err)
	}
	page, err = modelPage(logical, model, schema, root, append(selection, &ast.Field{Name: "id"}), 10)
	if err != nil || page.Key != "" || !slices.Equal(page.Fields, []catalog.PageField{{Output: "id", Input: "byID"}}) {
		t.Fatalf("primary page = %#v, error = %v", page, err)
	}
	_, err = modelPage(logical, model, schema, root, selection[:2], 10)
	if err == nil || !strings.Contains(err.Error(), "fully selected non-null unique key; use PageQuery or a registered document") {
		t.Fatalf("missing key diagnostic = %v", err)
	}
}
