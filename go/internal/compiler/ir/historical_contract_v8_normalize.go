package ir

import (
	"sort"
)

func normalizeContractV8(contract *contractV8ContractIR) {
	sort.Slice(contract.GraphQLTypes, func(i, j int) bool { return contract.GraphQLTypes[i].Name < contract.GraphQLTypes[j].Name })
	for index := range contract.GraphQLTypes {
		definition := &contract.GraphQLTypes[index]
		sort.Slice(definition.Fields, func(i, j int) bool { return definition.Fields[i].Name < definition.Fields[j].Name })
		for field := range definition.Fields {
			normalizeGraphQLTypeV8(&definition.Fields[field].Type)
		}
	}
	sort.Slice(contract.Models, func(i, j int) bool { return contract.Models[i].ModelID < contract.Models[j].ModelID })
	for i := range contract.Models {
		model := &contract.Models[i]
		sort.Slice(model.ScopeTemplates, func(a, b int) bool { return model.ScopeTemplates[a].ID < model.ScopeTemplates[b].ID })
		for index := range model.ScopeTemplates {
			template := &model.ScopeTemplates[index]
			sort.Slice(template.Parameters, func(a, b int) bool { return template.Parameters[a].Name < template.Parameters[b].Name })
		}
		sort.Slice(model.FactTemplates, func(a, b int) bool { return model.FactTemplates[a].ID < model.FactTemplates[b].ID })
		for index := range model.FactTemplates {
			template := &model.FactTemplates[index]
			sort.Slice(template.Parameters, func(a, b int) bool { return template.Parameters[a].Name < template.Parameters[b].Name })
		}
		if len(model.Fields) == 0 && len(model.FieldModes) != 0 {
			model.Fields = append([]contractV8FieldContractIR(nil), model.FieldModes...)
		}
		model.FieldModes = nil
		sort.Slice(model.Fields, func(a, b int) bool { return model.Fields[a].FieldID < model.Fields[b].FieldID })
		for fieldIndex := range model.Fields {
			sort.Slice(model.Fields[fieldIndex].Modes, func(a, b int) bool {
				return model.Fields[fieldIndex].Modes[a] < model.Fields[fieldIndex].Modes[b]
			})
		}
		sort.Slice(model.HookOwnedCreateFields, func(a, b int) bool {
			return model.HookOwnedCreateFields[a] < model.HookOwnedCreateFields[b]
		})
		if len(model.HookOwnedCreateFields) > 1 {
			write := 1
			for read := 1; read < len(model.HookOwnedCreateFields); read++ {
				if model.HookOwnedCreateFields[read] == model.HookOwnedCreateFields[write-1] {
					continue
				}
				model.HookOwnedCreateFields[write] = model.HookOwnedCreateFields[read]
				write++
			}
			model.HookOwnedCreateFields = model.HookOwnedCreateFields[:write]
		}
		sort.Slice(model.Selectors, func(a, b int) bool {
			if model.Selectors[a].Name != model.Selectors[b].Name {
				return model.Selectors[a].Name < model.Selectors[b].Name
			}
			return model.Selectors[a].KeyID < model.Selectors[b].KeyID
		})
		for selectorIndex := range model.Selectors {
			if model.Selectors[selectorIndex].Fields == nil {
				model.Selectors[selectorIndex].Fields = []FieldID{}
			}
		}
		sort.Slice(model.Operations, func(a, b int) bool { return model.Operations[a] < model.Operations[b] })
		if model.Aggregation != nil {
			sort.Slice(model.Aggregation.Dimensions, func(a, b int) bool { return model.Aggregation.Dimensions[a] < model.Aggregation.Dimensions[b] })
			sort.Slice(model.Aggregation.Measures, func(a, b int) bool { return model.Aggregation.Measures[a] < model.Aggregation.Measures[b] })
			sort.Slice(model.Aggregation.RelationDimensions, func(a, b int) bool {
				return model.Aggregation.RelationDimensions[a].Name < model.Aggregation.RelationDimensions[b].Name
			})
			if model.Aggregation.Dimensions == nil {
				model.Aggregation.Dimensions = []FieldID{}
			}
			if model.Aggregation.Measures == nil {
				model.Aggregation.Measures = []FieldID{}
			}
			if model.Aggregation.RelationDimensions == nil {
				model.Aggregation.RelationDimensions = []contractV8RelationDimensionContractIR{}
			}
			for relationIndex := range model.Aggregation.RelationDimensions {
				if model.Aggregation.RelationDimensions[relationIndex].Path == nil {
					model.Aggregation.RelationDimensions[relationIndex].Path = []RelationID{}
				}
			}
		}
		if model.Event != nil {
			if model.Event.MetadataFields == nil {
				model.Event.MetadataFields = []string{}
			}
			if model.Event.Schema.IdentityFields == nil {
				model.Event.Schema.IdentityFields = []contractV8EventFieldSchemaIR{}
			}
			if model.Event.Schema.SnapshotFields == nil {
				model.Event.Schema.SnapshotFields = []contractV8EventFieldSchemaIR{}
			}
			sort.Slice(model.Event.Schema.Enums, func(a, b int) bool { return model.Event.Schema.Enums[a].EnumID < model.Event.Schema.Enums[b].EnumID })
			for enumIndex := range model.Event.Schema.Enums {
				sort.Slice(model.Event.Schema.Enums[enumIndex].Members, func(a, b int) bool {
					return model.Event.Schema.Enums[enumIndex].Members[a] < model.Event.Schema.Enums[enumIndex].Members[b]
				})
				if model.Event.Schema.Enums[enumIndex].Members == nil {
					model.Event.Schema.Enums[enumIndex].Members = []EnumValueID{}
				}
			}
			if model.Event.Schema.Enums == nil {
				model.Event.Schema.Enums = []contractV8EventEnumSchemaIR{}
			}
		}
		sort.Slice(model.Computed, func(a, b int) bool {
			if model.Computed[a].Name != model.Computed[b].Name {
				return model.Computed[a].Name < model.Computed[b].Name
			}
			return model.Computed[a].ExtensionID < model.Computed[b].ExtensionID
		})
		for computedIndex := range model.Computed {
			computed := &model.Computed[computedIndex]
			sort.Slice(computed.Arguments, func(a, b int) bool { return computed.Arguments[a].Name < computed.Arguments[b].Name })
			sort.Slice(computed.Requires, func(a, b int) bool { return computed.Requires[a] < computed.Requires[b] })
			if computed.Arguments == nil {
				computed.Arguments = []contractV8GraphQLArgumentContractIR{}
			}
			if computed.Requires == nil {
				computed.Requires = []FieldID{}
			}
			normalizeGraphQLTypeV8(&computed.Result)
			for argumentIndex := range computed.Arguments {
				normalizeGraphQLTypeV8(&computed.Arguments[argumentIndex].Type)
			}
		}
		if model.Fields == nil {
			model.Fields = []contractV8FieldContractIR{}
		}
		if model.HookOwnedCreateFields == nil {
			model.HookOwnedCreateFields = []FieldID{}
		}
		if model.Selectors == nil {
			model.Selectors = []contractV8SelectorContractIR{}
		}
		if model.Operations == nil {
			model.Operations = []Operation{}
		}
		if model.Computed == nil {
			model.Computed = []contractV8ComputedFieldContractIR{}
		}
		for fieldIndex := range model.Fields {
			if model.Fields[fieldIndex].Modes == nil {
				model.Fields[fieldIndex].Modes = []FieldMode{}
			}
		}
	}
	sort.Slice(contract.Enums, func(i, j int) bool { return contract.Enums[i].EnumID < contract.Enums[j].EnumID })
	for enumIndex := range contract.Enums {
		sort.Slice(contract.Enums[enumIndex].Values, func(i, j int) bool {
			return contract.Enums[enumIndex].Values[i].ValueID < contract.Enums[enumIndex].Values[j].ValueID
		})
		if contract.Enums[enumIndex].Values == nil {
			contract.Enums[enumIndex].Values = []contractV8EnumValueContractIR{}
		}
	}
	sort.Slice(contract.CustomOperations, func(i, j int) bool {
		if contract.CustomOperations[i].Operation != contract.CustomOperations[j].Operation {
			return contract.CustomOperations[i].Operation < contract.CustomOperations[j].Operation
		}
		if contract.CustomOperations[i].Name != contract.CustomOperations[j].Name {
			return contract.CustomOperations[i].Name < contract.CustomOperations[j].Name
		}
		return contract.CustomOperations[i].ExtensionID < contract.CustomOperations[j].ExtensionID
	})
	for operationIndex := range contract.CustomOperations {
		operation := &contract.CustomOperations[operationIndex]
		if operation.Invalidation != nil {
			sort.Slice(operation.Invalidation.Dependencies, func(i, j int) bool {
				return operation.Invalidation.Dependencies[i].ID < operation.Invalidation.Dependencies[j].ID
			})
			for index := range operation.Invalidation.Dependencies {
				dependency := &operation.Invalidation.Dependencies[index]
				sort.Slice(dependency.Fields, func(i, j int) bool { return dependency.Fields[i] < dependency.Fields[j] })
				sort.Slice(dependency.FactTemplateIDs, func(i, j int) bool { return dependency.FactTemplateIDs[i] < dependency.FactTemplateIDs[j] })
			}
		}
		sort.Slice(operation.Arguments, func(i, j int) bool { return operation.Arguments[i].Name < operation.Arguments[j].Name })
		if operation.Arguments == nil {
			operation.Arguments = []contractV8GraphQLArgumentContractIR{}
		}
		normalizeGraphQLTypeV8(&operation.Result)
		if operation.Pagination != nil {
			normalizeGraphQLTypeV8(&operation.Pagination.Item)
		}
		for argumentIndex := range operation.Arguments {
			normalizeGraphQLTypeV8(&operation.Arguments[argumentIndex].Type)
		}
	}
	sort.Slice(contract.TxOperations, func(i, j int) bool {
		if contract.TxOperations[i].Name != contract.TxOperations[j].Name {
			return contract.TxOperations[i].Name < contract.TxOperations[j].Name
		}
		return contract.TxOperations[i].ExtensionID < contract.TxOperations[j].ExtensionID
	})
	sort.Slice(contract.ExtensionReceivers, func(i, j int) bool {
		if contract.ExtensionReceivers[i].PackagePath != contract.ExtensionReceivers[j].PackagePath {
			return contract.ExtensionReceivers[i].PackagePath < contract.ExtensionReceivers[j].PackagePath
		}
		return contract.ExtensionReceivers[i].Name < contract.ExtensionReceivers[j].Name
	})
	sort.Slice(contract.Methods, func(i, j int) bool {
		left, right := contract.Methods[i], contract.Methods[j]
		if left.Receiver.PackagePath != right.Receiver.PackagePath {
			return left.Receiver.PackagePath < right.Receiver.PackagePath
		}
		if left.Receiver.Name != right.Receiver.Name {
			return left.Receiver.Name < right.Receiver.Name
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		return left.Name < right.Name
	})
	if contract.Models == nil {
		contract.Models = []contractV8ModelContractIR{}
	}
	if contract.Enums == nil {
		contract.Enums = []contractV8EnumContractIR{}
	}
	if contract.Methods == nil {
		contract.Methods = []contractV8AttachedMethodIR{}
	}
	if contract.CustomOperations == nil {
		contract.CustomOperations = []contractV8CustomOperationContractIR{}
	}
}

func normalizeGraphQLTypeV8(value *contractV8GraphQLTypeIR) {
	if value != nil && value.Element != nil {
		normalizeGraphQLTypeV8(value.Element)
	}
}
