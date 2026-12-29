package schema

import (
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"slices"
)

func unavailableMutationOperations(model ir.ModelDeclIR, contract ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR) map[ir.Operation]string {
	unavailable := make(map[ir.Operation]string)
	create, update, updateMany := modelInputCapabilities(model, contract, relations)
	if !create {
		unavailable[ir.OperationCreate] = "has no client-owned create fields"
		unavailable[ir.OperationUpsert] = unavailable[ir.OperationCreate]
	}
	if !update {
		unavailable[ir.OperationUpdate] = "has no client-writable update fields"
		if create {
			unavailable[ir.OperationUpsert] = unavailable[ir.OperationUpdate]
		}
	}
	if model.OptimisticConcurrency != nil {
		unavailable[ir.OperationUpdateMany] = "uses optimistic concurrency, which requires a version for each row"
		unavailable[ir.OperationDeleteMany] = unavailable[ir.OperationUpdateMany]
	} else if !updateMany {
		unavailable[ir.OperationUpdateMany] = "has no client-writable bulk update fields"
	}
	return unavailable
}

// UnavailableModelOperations reports why selected model operations cannot use
// the shared GraphQL input and result shapes. An explicit private selection
// may refer to another private model through a declared analytics dimension.
func UnavailableModelOperations(compilation ir.CompilationIR, model ir.ModelDeclIR, contract ir.ModelContractIR, operations []ir.Operation, allowPrivate bool) map[ir.Operation]string {
	relations := make(map[ir.RelationID]ir.RelationIR, len(compilation.Model.Relations))
	for _, relation := range compilation.Model.Relations {
		relations[relation.ID] = relation
	}
	unavailable := unavailableMutationOperations(model, contract, relations)

	var analyticsOperations []ir.Operation
	for _, operation := range operations {
		switch operation {
		case ir.OperationAggregate, ir.OperationGroupBy, ir.OperationRelationGroupBy:
			analyticsOperations = append(analyticsOperations, operation)
		}
	}
	if len(analyticsOperations) == 0 {
		return unavailable
	}
	if contract.Aggregation == nil || !contract.Aggregation.Enabled {
		for _, operation := range analyticsOperations {
			unavailable[operation] = "requires Analytics"
		}
		return unavailable
	}

	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	contracts := make(map[ir.ModelID]ir.ModelContractIR, len(compilation.Contract.Models))
	for _, contract := range compilation.Contract.Models {
		contracts[contract.ModelID] = contract
	}
	fields := make(map[ir.FieldID]ir.FieldContractIR, len(contract.Fields))
	for _, field := range contract.Fields {
		fields[field.FieldID] = field
	}
	view := modelView{model: model, contract: contract, fields: fields, relations: relations}
	dimensions, _, relationDimensions, err := analyticsInputFields(view, models, contracts, slices.Contains(analyticsOperations, ir.OperationRelationGroupBy), allowPrivate)
	for _, operation := range analyticsOperations {
		if err != nil {
			unavailable[operation] = err.Error()
		} else if reason := unavailableAnalyticsOperation(operation, dimensions, relationDimensions); reason != "" {
			unavailable[operation] = reason
		}
	}
	return unavailable
}
