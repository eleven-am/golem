package compile

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestGraphQLDescriptionsDocumentPageAndInvalidation(t *testing.T) {
	const sdl = `type FeedPage { items: [String!]!, next: String }
type OwnedPage { title: String }
type Query { feed(topic: String!, take: Int, after: String): FeedPage!, owned: OwnedPage! }
type Subscription { feedChanges(topic: String!): Boolean! }
`
	const extension ir.ExtensionID = "feed"
	compilation := ir.CompilationIR{Contract: ir.ContractIR{
		GraphQLTypes: []ir.GraphQLTypeDefinitionIR{{Name: "FeedPage", Page: true}, {Name: "OwnedPage"}},
		CustomOperations: []ir.CustomOperationContractIR{{
			ExtensionID: extension, Operation: ir.CustomOperationQuery, Name: "feed", Pagination: &ir.CustomPaginationIR{},
			Invalidation: &ir.CustomInvalidationIR{SubscriptionField: "feedChanges"},
		}},
	}}
	result := Result{Descriptions: []ir.Description{
		{Extension: extension, GoName: "Feed", Text: "Returns news from the selected topic."},
		{Extension: extension, Argument: "topic", GoName: "Topic", Text: "The category of news to read."},
	}}
	document, diagnostics, err := graphqlschema.Describe(graphqlschema.Document{SDL: sdl}, GraphQLDescriptions(result, compilation))
	if err != nil || len(diagnostics) != 0 {
		t.Fatalf("Describe: diagnostics=%#v error=%v", diagnostics, err)
	}
	graph, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatal(err)
	}
	page := graph.Types["FeedPage"]
	if page.Description == "" || page.Fields.ForName("items").Description == "" || !strings.Contains(page.Fields.ForName("next").Description, "null") {
		t.Fatalf("page type or fields are missing continuation documentation: %#v", page)
	}
	if graph.Types["OwnedPage"].Description != "" {
		t.Fatal("an app-owned type acquired a framework description based on its name")
	}
	feed := graph.Query.Fields.ForName("feed")
	changes := graph.Subscription.Fields.ForName("feedChanges")
	if feed.Description != "Returns news from the selected topic." || !strings.Contains(changes.Description, "dependencies of feed") {
		t.Fatalf("query/invalidation descriptions = %q / %q", feed.Description, changes.Description)
	}
	if topic := changes.Arguments.ForName("topic").Description; topic != "The category of news to read." {
		t.Fatalf("invalidation argument description = %q", topic)
	}
}
