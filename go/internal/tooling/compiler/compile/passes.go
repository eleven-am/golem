package compile

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
)

func disabledGraphQLExtensions(interpreted methods.Result) []ir.Diagnostic {
	var diagnostics []ir.Diagnostic
	for _, definition := range interpreted.GraphQLTypes {
		diagnostics = append(diagnostics, ir.NewError("P5_GRAPHQL_DISABLED_EXTENSION", fmt.Sprintf("type %q exists only to extend GraphQL, which WithoutGraphQL disables", definition.Name), ir.SourceSpan{}))
	}
	for _, declaration := range interpreted.GraphQLComputed {
		diagnostics = append(diagnostics, ir.NewError("P5_GRAPHQL_DISABLED_EXTENSION", fmt.Sprintf("computed field %q exists only to extend GraphQL, which WithoutGraphQL disables", declaration.Field.Name), declaration.Span))
	}
	for _, declaration := range interpreted.GraphQLCustom {
		if declaration.Operation.Operation == ir.CustomOperationQuery {
			diagnostics = append(diagnostics, ir.NewError("P5_GRAPHQL_DISABLED_EXTENSION", fmt.Sprintf("custom query %q exists only to extend GraphQL, which WithoutGraphQL disables; call the resolver directly", declaration.Operation.Name), declaration.Span))
		}
	}
	return diagnostics
}

func applyRelationOptions(model *ir.ModelIR, options []methods.RelationOptionDeclaration) []ir.Diagnostic {
	byID := make(map[ir.RelationID]*ir.RelationIR, len(model.Relations))
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(model.Models))
	for _, entry := range model.Models {
		models[entry.ID] = entry
	}
	for index := range model.Relations {
		byID[model.Relations[index].ID] = &model.Relations[index]
	}
	var diagnostics []ir.Diagnostic
	seen := make(map[ir.RelationID]struct{}, len(options))
	for _, option := range options {
		if option.Provider != ir.ProviderScopePortable {
			diagnostics = append(diagnostics, ir.NewError("P1_RELATION_OPTION_PROVIDER_UNSUPPORTED", "provider-scoped relation actions cannot be represented by portable ForeignKeyIR", option.Span))
			continue
		}
		edge := byID[option.RelationID]
		if edge == nil || edge.ForeignKey == nil {
			diagnostics = append(diagnostics, ir.NewError("P1_RELATION_OPTION_MISSING", fmt.Sprintf("relation option references unknown relation %s", option.RelationID), option.Span))
			continue
		}
		if _, duplicate := seen[option.RelationID]; duplicate {
			diagnostics = append(diagnostics, ir.NewError("P1_RELATION_OPTION_DUPLICATE", fmt.Sprintf("relation %s is refined more than once", option.RelationID), option.Span))
		}
		seen[option.RelationID] = struct{}{}
		if option.OnUpdate == nil && option.OnDelete == nil {
			diagnostics = append(diagnostics, ir.NewError("P1_RELATION_OPTION_EMPTY", "relation refinement must set an update or delete action", option.Span))
		}
		if option.ModelID != edge.SourceModel || option.RelationField != edge.SourceField {
			diagnostics = append(diagnostics, ir.NewError("P1_RELATION_OPTION_OWNER", fmt.Sprintf("relation option does not belong to source field %s", edge.SourceField), option.Span))
		}
		for _, action := range []*ir.ReferentialAction{option.OnUpdate, option.OnDelete} {
			if action == nil {
				continue
			}
			for _, fieldID := range edge.LocalFields {
				field := modelField(models[edge.SourceModel], fieldID)
				if *action == ir.ActionSetNull && (field == nil || field.Scalar == nil || !field.Scalar.Nullable) {
					diagnostics = append(diagnostics, ir.NewError("P1_RELATION_SET_NULL", "SetNull requires every local foreign-key field to be nullable", option.Span))
				}
				if *action == ir.ActionSetDefault && (field == nil || field.Scalar == nil || field.Scalar.Default == nil || field.Scalar.Default.Producer == ir.ProducerApplication) {
					diagnostics = append(diagnostics, ir.NewError("P1_RELATION_SET_DEFAULT", "SetDefault requires database/provider-produced defaults on every local foreign-key field", option.Span))
				}
			}
		}
	}
	ir.SortDiagnostics(diagnostics)
	if len(diagnostics) != 0 {
		return diagnostics
	}
	for _, option := range options {
		edge := byID[option.RelationID]
		if option.OnUpdate != nil {
			edge.ForeignKey.OnUpdate = *option.OnUpdate
		}
		if option.OnDelete != nil {
			edge.ForeignKey.OnDelete = *option.OnDelete
		}
	}
	return diagnostics
}

func modelField(model ir.ModelDeclIR, id ir.FieldID) *ir.FieldIR {
	for index := range model.Fields {
		if model.Fields[index].ID == id {
			return &model.Fields[index]
		}
	}
	return nil
}

func populateContractFields(raw ir.RawDeclIR, compilation *ir.CompilationIR) {
	rawModels := make(map[string]ir.RawModelDecl, len(raw.Models))
	for _, model := range raw.Models {
		rawModels[model.PackagePath+"\x00"+model.GoName] = model
	}
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	for index := range compilation.Contract.Models {
		contract := &compilation.Contract.Models[index]
		model := models[contract.ModelID]
		existing := make(map[ir.FieldID]ir.FieldContractIR, len(contract.Fields)+len(contract.FieldModes))
		for _, field := range contract.Fields {
			existing[field.FieldID] = field
		}
		for _, field := range contract.FieldModes {
			existing[field.FieldID] = field
		}
		rawModel := rawModels[model.Go.PackagePath+"\x00"+model.Go.Name]
		rawByName := make(map[string]ir.RawFieldDecl, len(rawModel.Fields))
		for _, field := range rawModel.Fields {
			rawByName[field.GoName] = field
		}
		contract.Fields = contract.Fields[:0]
		for _, field := range model.Fields {
			entry, exists := existing[field.ID]
			if !exists {
				entry = ir.FieldContractIR{FieldID: field.ID, Modes: []ir.FieldMode{ir.ModeVisible}}
			}
			entry.GraphQLName = graphqlcontract.LowerCamel(field.GoName)
			if rawField, ok := rawByName[field.GoName]; ok {
				if graphql, ok := rawAttribute(rawField.GolemAttrs, "graphql"); ok {
					entry.GraphQLName = graphql
				}
				if field.Kind == ir.FieldRelation {
					entry.Modes = relationModes(rawField)
				}
			}
			if entry.Modes == nil {
				entry.Modes = []ir.FieldMode{ir.ModeVisible}
			}
			contract.Fields = append(contract.Fields, entry)
		}
		contract.FieldModes = nil
	}
}

func relationModes(field ir.RawFieldDecl) []ir.FieldMode {
	if _, ok := rawAttribute(field.GolemAttrs, "hidden"); ok {
		return []ir.FieldMode{ir.ModeHidden}
	}
	modes := []ir.FieldMode{ir.ModeVisible}
	if _, ok := rawAttribute(field.GolemAttrs, "readonly"); ok {
		modes = []ir.FieldMode{ir.ModeReadOnly}
	} else if _, ok := rawAttribute(field.GolemAttrs, "immutable"); ok {
		modes = []ir.FieldMode{ir.ModeImmutable}
	}
	if _, ok := rawAttribute(field.GolemAttrs, "internal"); !ok {
		return modes
	}
	if modes[0] == ir.ModeVisible {
		return []ir.FieldMode{ir.ModeInternal}
	}
	return append(modes, ir.ModeInternal)
}

func rawAttribute(attributes []ir.RawAttribute, name string) (string, bool) {
	for _, attribute := range attributes {
		if attribute.Name == name {
			if attribute.RawValue == nil {
				return "", true
			}
			return *attribute.RawValue, true
		}
	}
	return "", false
}
