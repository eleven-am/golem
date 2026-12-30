package catalog

import (
	"strings"
	"testing"
)

const documentedSDL = `
"Lifecycle state of a published article."
enum State {
  "Available to readers."
  PUBLISHED
  "Waiting for editorial review."
  DRAFT
}
"Filters articles by editorial state."
input Filter {
  "Only match articles in this state."
  state: State!
}
"An entry in the editorial catalog."
type Article {
  "Current editorial state of the article."
  state: State!
  "Computes an editorial preview."
  preview("Limits the preview to this many words." wordLimit: Int!): String!
}
type Query {
  "Finds the first matching article."
  article("Limits the eligible articles." filter: Filter!): Article!
}
`

func TestCatalogPublishesVariableAndEnumChoiceDescriptions(t *testing.T) {
	document := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "tools/article.graphql", OperationName: "Read", Source: `
query Read($state: State!, $includeState: Boolean!) {
  article(filter: { state: $state }) { state @include(if: $includeState) }
}`}
	built, err := BuildDocumentCatalog(documentedSDL, []Document{document}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Only match articles in this state.", "Includes the conditional selection when true.", "Available to readers.", "Waiting for editorial review."} {
		if !strings.Contains(string(built.Published), want) {
			t.Errorf("catalog missing %q", want)
		}
	}
}

func TestCatalogFreezesAnExplicitComputedFieldAndItsArguments(t *testing.T) {
	document := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "tools/article_preview.graphql", OperationName: "ReadPreview", Source: `
query ReadPreview($state: State!) {
  article(filter: { state: $state }) { preview(wordLimit: 25) }
}`}
	built, err := BuildDocumentCatalog(documentedSDL, []Document{document}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(built.Executables) != 1 || !strings.Contains(built.Executables[0].Source, "preview(wordLimit: 25)") {
		t.Fatalf("expected the tool to freeze the computed field and its argument: %+v", built.Executables)
	}
	if !strings.Contains(string(built.Published), "Computes an editorial preview.") || strings.Contains(string(built.Published), "wordLimit") {
		t.Fatalf("unexpected computed field tool schema: %s", built.Published)
	}
}

func TestCatalogRejectsIncompleteEffectiveDescriptions(t *testing.T) {
	for _, test := range []struct {
		name, source, old, replacement, want string
	}{
		{"tool override", "TODO: summarize the operation", "", "", "operation \"Read\""},
		{"variable argument", "", `"Limits the eligible articles." filter`, "filter", "Query.article(filter)"},
		{"input member", "", `"Only match articles in this state."`, `"TODO"`, "Filter.state"},
		{"selected field", "", `"Current editorial state of the article."`, `"TBD"`, "Article.state"},
		{"enum choice", "", `"Available to readers."`, `"FIXME"`, "State.PUBLISHED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			document := Document{Metadata: fixtureToolMetadata("Read article", true), SourceName: "tools/article.graphql", OperationName: "Read", Description: test.source,
				Source: `query Read($filter: Filter!) { article(filter: $filter) { state } }`}
			sdl := strings.Replace(documentedSDL, test.old, test.replacement, 1)
			_, err := BuildDocumentCatalog(sdl, []Document{document}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "description") {
				t.Fatalf("got %v, want a description error naming %s", err, test.want)
			}
		})
	}
}
