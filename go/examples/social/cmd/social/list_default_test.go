package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestRelationListDefaultMatchesAdvertisedDefault(t *testing.T) {
	source, err := os.ReadFile(filepath.Join(socialHostRoot(t), "social", "zz_golem_graphql.schema.graphqls"))
	if err != nil {
		t.Fatal(err)
	}
	document, err := parser.ParseSchema(&ast.Source{Name: "zz_golem_graphql.schema.graphqls", Input: string(source)})
	if err != nil {
		t.Fatal(err)
	}
	rootDefaults := map[string]string{}
	type relation struct{ owner, field, element, advertised string }
	var relations []relation
	for _, owner := range document.Definitions {
		if owner.Kind != ast.Object {
			continue
		}
		for _, field := range owner.Fields {
			if owner.Name == "Query" {
				size := field.Arguments.ForName("first")
				page := document.Definitions.ForName(field.Type.NamedType)
				if size == nil || size.Type.NamedType != "Int" || size.DefaultValue == nil ||
					size.DefaultValue.Kind != ast.IntValue || page == nil {
					continue
				}
				items := page.Fields.ForName("items")
				if items != nil && items.Type.Elem != nil && items.Type.Elem.NonNull && items.Type.Elem.NamedType != "" {
					rootDefaults[items.Type.Elem.NamedType] = size.DefaultValue.Raw
				}
				continue
			}
			take := field.Arguments.ForName("take")
			element := field.Type.Elem
			if take == nil || take.Type.NamedType != "Int" || take.DefaultValue == nil ||
				take.DefaultValue.Kind != ast.IntValue || element == nil || !element.NonNull || element.NamedType == "" {
				continue
			}
			relations = append(relations, relation{owner.Name, field.Name, element.NamedType, take.DefaultValue.Raw})
		}
	}
	if len(rootDefaults) == 0 || len(relations) == 0 {
		t.Fatalf("no list defaults found: roots=%v relations=%d", rootDefaults, len(relations))
	}
	for _, item := range relations {
		want, ok := rootDefaults[item.element]
		if !ok {
			t.Fatalf("%s.%s lists %s, which has no findMany root to compare with", item.owner, item.field, item.element)
		}
		if item.advertised != want {
			t.Errorf("%s.%s advertises take %s but %s lists default to %s", item.owner, item.field, item.advertised, item.element, want)
		}
	}
}
