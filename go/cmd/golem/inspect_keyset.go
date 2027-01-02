package main

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func uncoveredListOrderings(compilation ir.CompilationIR) []ir.Diagnostic {
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	var diagnostics []ir.Diagnostic
	for _, contract := range compilation.Contract.Models {
		if !contract.Exposed || !slices.Contains(contract.Operations, ir.OperationFindMany) {
			continue
		}
		model := models[contract.ModelID]
		if model.PrimaryKey == nil || len(model.PrimaryKey.Fields) == 0 {
			continue
		}
		fields := make(map[ir.FieldID]ir.FieldIR, len(model.Fields))
		for _, field := range model.Fields {
			fields[field.ID] = field
		}
		for _, exposed := range contract.Fields {
			field := fields[exposed.FieldID]
			if field.Scalar == nil || !field.Scalar.Type.SupportsSeek() || ir.IsRowVersionField(field) || !ir.ModesGraphQLReadable(exposed.Modes) || slices.Contains(model.PrimaryKey.Fields, field.ID) {
				continue
			}
			if hasListOrderIndex(model, field.ID, compilation.Model.Providers) {
				continue
			}
			diagnostics = append(diagnostics, ir.Diagnostic{
				Code:     "P8_GRAPHQL_PAGE_ORDER_INDEX",
				Severity: ir.SeverityWarning,
				Message:  fmt.Sprintf("%s ordering by %s has no declared index with that field and the primary-key suffix on every provider", contract.Roots.FindMany, exposed.GraphQLName),
				Hint:     "Check the query plan for the ordering and filters your application uses. The page size does not bound a database sort.",
			})
		}
	}
	ir.SortDiagnostics(diagnostics)
	return diagnostics
}

func hasListOrderIndex(model ir.ModelDeclIR, field ir.FieldID, providers []ir.Provider) bool {
	order := append([]ir.FieldID{field}, model.PrimaryKey.Fields...)
	for _, unique := range model.Uniques {
		if slices.Equal(unique.Fields, order) {
			return true
		}
	}
	for _, provider := range providers {
		covered := slices.ContainsFunc(model.Indexes, func(index ir.IndexIR) bool {
			if index.Predicate != nil || index.Method != ir.IndexBTree || len(index.Keys) < len(order) {
				return false
			}
			if index.Provider != ir.ProviderScopePortable && string(index.Provider) != string(provider) {
				return false
			}
			for i, field := range order {
				if key := index.Keys[i]; key.Column == nil || *key.Column != field || key.Expr != nil || key.OpClass != nil || key.Direction != ir.SortAsc {
					return false
				}
			}
			return true
		})
		if !covered {
			return false
		}
	}
	return len(providers) != 0
}
