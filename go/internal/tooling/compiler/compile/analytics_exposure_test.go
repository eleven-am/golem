package compile

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqloperation "github.com/eleven-am/golem/go/internal/graphql/operation"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

func TestPublicAnalyticsIgnoresUnselectedPrivateRelationDimensions(t *testing.T) {
	config := modelExposureFixture(t, `
func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(
		golem.Analytics[Note](golem.AnalyticsRelationDimensions(
			golem.NamedRelationDimension("privateLabel", golem.Via(Notes.Private, golem.DimensionField(Privates.Label))),
		)),
		golem.GraphQL[Note](golem.GraphQLOperations(golem.GraphQLAggregate, golem.GraphQLGroupBy)),
	)
}

func (Private) GolemModel() golem.ModelSpec[Private] {
	return golem.DefineModel(golem.Expose[Private](golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, `+fixtureMCPMetadata("Find private record", true)+`))))
}
`, "Private")
	const id = "ID int64 `db:\"id\" golem:\"pk\"`"
	replaceExposureFixtureSource(t, config.Dir, id, id+"\n\tPrivateID int64 `db:\"private_id\"`\n\tPrivate *Private `db:\"-\" golem:\"relation=belongs_to;fields=private_id;references=id;internal\"`")
	const privateModel = "model;table=privates\"`\n\t" + id
	replaceExposureFixtureSource(t, config.Dir, privateModel, privateModel+"\n\tLabel string `db:\"label\"`")
	result := requireExposureCompilation(t, config)
	compilation := *result.Compilation

	t.Run("SDL", func(t *testing.T) {
		document, err := graphqlschema.Build(compilation)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(document.SDL, "aggregateNotes(") || !strings.Contains(document.SDL, "groupByNotes(") ||
			strings.Contains(document.SDL, "privateLabel") || strings.Contains(document.SDL, "relationGroupByNotes(") {
			t.Fatalf("unexpected public SDL:\n%s", document.SDL)
		}
	})
	t.Run("runtime binding", func(t *testing.T) {
		if _, err := graphqloperation.New(compilation, graphqloperation.Limits{}); err != nil {
			t.Fatal(err)
		}
	})

	for index := range compilation.Contract.Models {
		model := &compilation.Contract.Models[index]
		if model.GraphQLName == "Note" {
			model.Operations = append(model.Operations, ir.OperationRelationGroupBy)
		}
	}
	if _, err := graphqlschema.Build(compilation); err == nil || !strings.Contains(err.Error(), "privateLabel") {
		t.Fatalf("SDL accepted a publicly enabled private dimension: %v", err)
	}
	if _, err := graphqloperation.New(compilation, graphqloperation.Limits{}); err == nil || !strings.Contains(err.Error(), "privateLabel") {
		t.Fatalf("runtime binding accepted a publicly enabled private dimension: %v", err)
	}
}
