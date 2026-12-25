package compile

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	"github.com/eleven-am/golem/go/internal/policy/scopecontract"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	compilerconcurrency "github.com/eleven-am/golem/go/internal/tooling/compiler/concurrency"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/resolve"
)

func finish(raw ir.RawDeclIR, compilation ir.CompilationIR, diagnostics []ir.Diagnostic) Result {
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, validateComplete(compilation)...)
	}
	if hasErrors(diagnostics) {
		ir.SortDiagnostics(diagnostics)
		return Result{Diagnostics: diagnostics}
	}
	canonical, err := canonicalCompilation(compilation)
	if err != nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_CANONICALIZATION_FAILED", err.Error(), raw.Root.Span)}}
	}
	modelFingerprint, err := ir.ModelFingerprint(canonical.Model)
	if err != nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_MODEL_FINGERPRINT_FAILED", err.Error(), raw.Root.Span)}}
	}
	contractFingerprint, err := ir.ContractFingerprint(canonical.Contract)
	if err != nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_CONTRACT_FINGERPRINT_FAILED", err.Error(), raw.Root.Span)}}
	}
	return Result{Compilation: &canonical, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint, GraphQL: !raw.Root.WithoutGraphQL, Diagnostics: []ir.Diagnostic{}}
}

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

func canonicalCompilation(compilation ir.CompilationIR) (ir.CompilationIR, error) {
	model, err := ir.CanonicalModel(compilation.Model)
	if err != nil {
		return ir.CompilationIR{}, err
	}
	contract, err := ir.CanonicalContract(compilation.Contract)
	if err != nil {
		return ir.CompilationIR{}, err
	}
	var result ir.CompilationIR
	if err := json.Unmarshal(model, &result.Model); err != nil {
		return ir.CompilationIR{}, err
	}
	if err := json.Unmarshal(contract, &result.Contract); err != nil {
		return ir.CompilationIR{}, err
	}
	return result, nil
}

func modelNestedWriteLevels(patches []graphqlcontract.ModelPatch) map[ir.ModelID]ir.NestedWriteLevel {
	levels := map[ir.ModelID]ir.NestedWriteLevel{}
	for _, patch := range patches {
		if patch.NestedWrites != nil {
			levels[patch.ModelID] = *patch.NestedWrites
		}
	}
	return levels
}

func validateComplete(compilation ir.CompilationIR) []ir.Diagnostic {
	diagnostics := compilerconcurrency.ValidateAgreement(compilation)
	diagnostics = append(diagnostics, resolve.ValidateNestedWrites(compilation)...)
	if err := ir.ValidateDataIncarnation(compilation); err != nil {
		diagnostics = append(diagnostics, ir.NewError("P12_DATA_INCARNATION_CONTRACT", err.Error(), ir.SourceSpan{}))
	}
	if err := scopecontract.Validate(compilation.Model, compilation.Contract); err != nil {
		diagnostics = append(diagnostics, ir.NewError("P05_SCOPE_CONTRACT", err.Error(), ir.SourceSpan{}))
	}
	semanticOwners := make(map[ir.ObjectID]struct{})
	for _, extension := range compilation.Model.Extensions {
		if extension.Kind == semanticcontract.IndexKind {
			semanticOwners[extension.Owner] = struct{}{}
		}
	}
	modelIDs := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	fieldModels := make(map[ir.FieldID]ir.ModelID)
	for _, model := range compilation.Model.Models {
		if _, duplicate := modelIDs[model.ID]; duplicate {
			diagnostics = append(diagnostics, ir.NewError("P1_MODEL_ID_DUPLICATE", fmt.Sprintf("model ID %s is duplicated", model.ID), ir.SourceSpan{}))
		}
		modelIDs[model.ID] = model
		if model.PrimaryKey == nil || len(model.PrimaryKey.Fields) == 0 {
			diagnostics = append(diagnostics, ir.NewError("P1_PRIMARY_KEY_MISSING", fmt.Sprintf("model %s requires a primary key", model.LogicalName), ir.SourceSpan{}))
		}
		if _, semantic := semanticOwners[ir.ObjectID(model.ID)]; semantic {
			if model.PrimaryKey == nil || len(model.PrimaryKey.Fields) == 0 {
				diagnostics = append(diagnostics, ir.NewError("P9_SEMANTIC_IDENTITY", "semantic indexes require a primary identity", ir.SourceSpan{}))
			} else {
				for _, fieldID := range model.PrimaryKey.Fields {
					field, ok := completeField(model, fieldID)
					if !ok || field.Scalar == nil || !semanticIdentityType(field.Scalar.Type.Kind) {
						diagnostics = append(diagnostics, ir.NewError("P9_SEMANTIC_IDENTITY_TYPE", "semantic indexes support String, UUID, Int16, Int32, and Int64 primary identity components", ir.SourceSpan{}))
						break
					}
				}
			}
		}
		for _, field := range model.Fields {
			if owner, duplicate := fieldModels[field.ID]; duplicate {
				diagnostics = append(diagnostics, ir.NewError("P1_FIELD_ID_DUPLICATE", fmt.Sprintf("field ID %s is shared by models %s and %s", field.ID, owner, model.ID), ir.SourceSpan{}))
			}
			fieldModels[field.ID] = model.ID
			if field.Kind == ir.FieldRelation && field.Relation == nil || field.Kind != ir.FieldRelation && field.Scalar == nil {
				diagnostics = append(diagnostics, ir.NewError("P1_FIELD_IR_INCOMPLETE", fmt.Sprintf("field %s has incomplete normalized metadata", field.ID), ir.SourceSpan{}))
			}
		}
	}
	contractModels := make(map[ir.ModelID]struct{}, len(compilation.Contract.Models))
	for _, model := range compilation.Contract.Models {
		persisted := modelIDs[model.ModelID]
		if persisted.ID == "" {
			diagnostics = append(diagnostics, ir.NewError("P1_CONTRACT_MODEL_MISSING", fmt.Sprintf("contract references unknown model %s", model.ModelID), ir.SourceSpan{}))
		}
		contractModels[model.ModelID] = struct{}{}
		contractFields := make(map[ir.FieldID]struct{}, len(model.Fields))
		for _, field := range model.Fields {
			if fieldModels[field.FieldID] != model.ModelID {
				diagnostics = append(diagnostics, ir.NewError("P1_CONTRACT_FIELD_MISSING", fmt.Sprintf("contract field %s does not belong to model %s", field.FieldID, model.ModelID), ir.SourceSpan{}))
			}
			contractFields[field.FieldID] = struct{}{}
		}
		for _, field := range persisted.Fields {
			if _, exists := contractFields[field.ID]; !exists {
				diagnostics = append(diagnostics, ir.NewError("P1_CONTRACT_FIELD_MISSING", fmt.Sprintf("field %s has no contract entry", field.ID), ir.SourceSpan{}))
			}
		}
	}
	for modelID := range modelIDs {
		if _, exists := contractModels[modelID]; !exists {
			diagnostics = append(diagnostics, ir.NewError("P1_CONTRACT_MODEL_MISSING", fmt.Sprintf("model %s has no contract entry", modelID), ir.SourceSpan{}))
		}
	}
	providers := append([]ir.Provider(nil), compilation.Model.Providers...)
	sort.Slice(providers, func(i, j int) bool { return providers[i] < providers[j] })
	for index := 1; index < len(providers); index++ {
		if providers[index] == providers[index-1] {
			diagnostics = append(diagnostics, ir.NewError("P1_PROVIDER_DUPLICATE", fmt.Sprintf("provider %s is duplicated", providers[index]), ir.SourceSpan{}))
		}
	}
	ir.SortDiagnostics(diagnostics)
	return diagnostics
}

func completeField(model ir.ModelDeclIR, fieldID ir.FieldID) (ir.FieldIR, bool) {
	for _, field := range model.Fields {
		if field.ID == fieldID {
			return field, true
		}
	}
	return ir.FieldIR{}, false
}

func semanticIdentityType(kind ir.LogicalTypeKind) bool {
	switch kind {
	case ir.TypeString, ir.TypeUUID, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return true
	default:
		return false
	}
}

func hasErrors(diagnostics []ir.Diagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == ir.SeverityError {
			return true
		}
	}
	return false
}
