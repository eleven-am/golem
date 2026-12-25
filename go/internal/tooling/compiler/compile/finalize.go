package compile

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	"github.com/eleven-am/golem/go/internal/policy/scopecontract"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	compilerconcurrency "github.com/eleven-am/golem/go/internal/tooling/compiler/concurrency"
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

func finishWithMetadata(raw ir.RawDeclIR, compilation ir.CompilationIR, diagnostics []ir.Diagnostic, nestedWriteSources map[ir.FieldID]resolve.LevelSource, specs []modelcodegen.PackageSpec, modulePath, moduleDir string) Result {
	result := finish(raw, compilation, diagnostics)
	if result.Compilation != nil {
		result.NestedWriteSources = nestedWriteSources
		result.Packages = append([]modelcodegen.PackageSpec(nil), specs...)
		result.ModulePath = modulePath
		result.ModuleDir = moduleDir
	}
	return result
}
