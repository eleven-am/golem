package main

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestInspectWarnsWhenGeneratedOrderLacksIndexPrefix(t *testing.T) {
	id, title := ir.FieldID("id"), ir.FieldID("title")
	model := ir.ModelDeclIR{
		ID: "note", PrimaryKey: &ir.KeyIR{Fields: []ir.FieldID{id}},
		Fields: []ir.FieldIR{
			{ID: id, Scalar: &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeUUID}}},
			{ID: title, Scalar: &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeString}}},
		},
	}
	compilation := ir.CompilationIR{
		Model: ir.ModelIR{Providers: []ir.Provider{ir.SQLite, ir.PostgreSQL}, Models: []ir.ModelDeclIR{model}},
		Contract: ir.ContractIR{Models: []ir.ModelContractIR{{
			ModelID: model.ID, Exposed: true, Operations: []ir.Operation{ir.OperationFindMany}, Roots: ir.GraphQLRootNamesIR{FindMany: "notes"},
			Fields: []ir.FieldContractIR{{FieldID: id, GraphQLName: "id"}, {FieldID: title, GraphQLName: "title"}},
		}}},
	}
	index := ir.IndexIR{Method: ir.IndexBTree, Provider: ir.ProviderScopeSQLite, Keys: []ir.IndexKeyIR{{Column: &title, Direction: ir.SortAsc}, {Column: &id, Direction: ir.SortAsc}}}
	compilation.Model.Models[0].Indexes = []ir.IndexIR{index}
	warnings := uncoveredListOrderings(compilation)
	if len(warnings) != 1 || warnings[0].Code != "P8_GRAPHQL_PAGE_ORDER_INDEX" || warnings[0].Severity != ir.SeverityWarning || !strings.Contains(warnings[0].Message, "notes ordering by title") {
		t.Fatalf("expected one warning about notes.title without index coverage for PostgreSQL, got %+v", warnings)
	}
	index.Provider = ir.ProviderScopePortable
	compilation.Model.Models[0].Indexes = []ir.IndexIR{index}
	if warnings := uncoveredListOrderings(compilation); len(warnings) != 0 {
		t.Fatalf("portable index with primary-key suffix still warned: %+v", warnings)
	}
}
