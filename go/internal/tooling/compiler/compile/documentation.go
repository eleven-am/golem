package compile

import "github.com/eleven-am/golem/go/internal/compiler/ir"

type descriptionKey struct {
	owner  ir.GoNamedTypeIR
	member string
}

// GraphQLDescriptions maps source declarations to their normalized public names.
func GraphQLDescriptions(result Result, compilation ir.CompilationIR) []ir.Description {
	type location struct{ typ, field string }
	extensions := map[ir.ExtensionID]location{}
	invalidationRoots := map[ir.ExtensionID]string{}
	models := map[ir.ModelID]ir.ModelDeclIR{}
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	modelDocs := map[descriptionKey]ir.Description{}
	for _, doc := range result.ModelDocumentation {
		name := doc.Field
		if name == "" {
			name = doc.Model
		}
		modelDocs[descriptionKey{ir.GoNamedTypeIR{PackagePath: doc.PackagePath, Name: doc.Model}, doc.Field}] = ir.Description{GoName: name, Text: doc.Description, Span: doc.Span}
	}
	var descriptions []ir.Description
	for _, contract := range compilation.Contract.Models {
		if !contract.Exposed {
			continue
		}
		model := models[contract.ModelID]
		if doc, ok := modelDocs[descriptionKey{owner: model.Go}]; ok {
			doc.Type = contract.GraphQLName
			descriptions = append(descriptions, doc)
		}
		fields := map[ir.FieldID]string{}
		for _, field := range model.Fields {
			fields[field.ID] = field.GoName
		}
		for _, field := range contract.Fields {
			if doc, ok := modelDocs[descriptionKey{model.Go, fields[field.FieldID]}]; ok {
				doc.Type, doc.Field = contract.GraphQLName, field.GraphQLName
				descriptions = append(descriptions, doc)
				for _, suffix := range []string{"CreateInput", "UpdateInput", "UpdateManyInput", "WhereInput", "OrderByInput", "ScalarField"} {
					doc.Type = contract.GraphQLName + suffix
					descriptions = append(descriptions, doc)
				}
			}
		}
		descriptions = append(descriptions, generatedRootDescriptions(contract)...)
		for _, field := range contract.Computed {
			extensions[field.ExtensionID] = location{contract.GraphQLName, field.Name}
		}
	}
	for _, definition := range compilation.Contract.GraphQLTypes {
		if definition.Page {
			descriptions = append(descriptions,
				ir.Description{Type: definition.Name, Text: "A page of results with a cursor for continuing the query."},
				ir.Description{Type: definition.Name, Field: "items", Text: "The results returned on this page."},
				ir.Description{Type: definition.Name, Field: "next", Text: "The opaque cursor to pass as after for the next page, or null when traversal is complete."},
			)
		}
	}
	for _, op := range compilation.Contract.CustomOperations {
		root := "Query"
		if op.Operation == ir.CustomOperationMutation {
			root = "Mutation"
		}
		extensions[op.ExtensionID] = location{root, op.Name}
		if op.Invalidation != nil {
			field := op.Invalidation.SubscriptionField
			invalidationRoots[op.ExtensionID] = field
			descriptions = append(descriptions, ir.Description{Type: "Subscription", Field: field,
				Text: "Signals when dependencies of " + op.Name + " change and its results should be fetched again."})
		}
	}
	for _, doc := range result.Descriptions {
		if doc.Extension != "" {
			target, ok := extensions[doc.Extension]
			if !ok {
				continue
			}
			doc.Type, doc.Field = target.typ, target.field
			if field := invalidationRoots[doc.Extension]; field != "" && doc.Argument != "" {
				argument := doc
				argument.Type, argument.Field = "Subscription", field
				descriptions = append(descriptions, argument)
			}
		}
		descriptions = append(descriptions, doc)
	}
	return append(descriptions, graphQLEnumDescriptions(result, compilation)...)
}

func graphQLEnumDescriptions(result Result, compilation ir.CompilationIR) []ir.Description {
	model := map[ir.EnumID]ir.EnumIR{}
	for _, enum := range compilation.Model.Enums {
		model[enum.ID] = enum
	}
	metadata := map[descriptionKey]ir.Description{}
	for _, doc := range result.EnumDocumentation {
		name := doc.Member
		if name == "" {
			name = doc.Enum
		}
		metadata[descriptionKey{ir.GoNamedTypeIR{PackagePath: doc.PackagePath, Name: doc.Enum}, doc.Member}] = ir.Description{GoName: name, Text: doc.Description, Span: doc.Span}
	}
	var descriptions []ir.Description
	for _, enum := range compilation.Contract.Enums {
		source := model[enum.EnumID]
		if doc, ok := metadata[descriptionKey{owner: source.Go}]; ok {
			doc.Type = enum.GraphQLName
			descriptions = append(descriptions, doc)
		}
		members := map[ir.EnumValueID]string{}
		for _, member := range source.Values {
			members[member.ID] = member.GoName
		}
		for _, member := range enum.Values {
			if doc, ok := metadata[descriptionKey{source.Go, members[member.ValueID]}]; ok {
				doc.Type, doc.Field = enum.GraphQLName, member.GraphQLName
				descriptions = append(descriptions, doc)
			}
		}
	}
	return descriptions
}

func generatedRootDescriptions(model ir.ModelContractIR) []ir.Description {
	name, root := model.GraphQLName, model.Roots
	candidates := []ir.Description{
		{Type: "Query", Field: root.FindOne, Text: "Find a " + name + " by a unique selector."},
		{Type: "Query", Field: root.FindMany, Text: "List matching " + name + " records visible to the caller."},
		{Type: "Query", Field: root.Aggregate, Text: "Summarize matching " + name + " records."},
		{Type: "Query", Field: root.GroupBy, Text: "Summarize groups of matching " + name + " records by local fields."},
		{Type: "Query", Field: root.RelationGroupBy, Text: "Summarize groups of matching " + name + " records using relation fields."},
		{Type: "Mutation", Field: root.Create, Text: "Create a " + name + " record."},
		{Type: "Mutation", Field: root.Update, Text: "Update a " + name + " record selected by a unique key."},
		{Type: "Mutation", Field: root.Upsert, Text: "Update a selected " + name + " record or create it if it is absent."},
		{Type: "Mutation", Field: root.Delete, Text: "Delete a " + name + " record selected by a unique key."},
		{Type: "Mutation", Field: root.UpdateMany, Text: "Update matching " + name + " records."},
		{Type: "Mutation", Field: root.DeleteMany, Text: "Delete matching " + name + " records."},
		{Type: "Subscription", Field: root.Events, Text: "Watch changes to matching " + name + " records."},
	}
	var docs []ir.Description
	for _, doc := range candidates {
		if doc.Field != "" {
			docs = append(docs, doc)
		}
	}
	return docs
}
