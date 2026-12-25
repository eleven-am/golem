package keyindex

import (
	"fmt"
	"regexp"
	"sort"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type modelLinker struct {
	model       ir.ModelDeclIR
	raw         *ir.RawModelDecl
	registry    *ir.IDRegistry
	fields      map[ir.FieldID]ir.FieldIR
	byGoName    map[string]ir.FieldIR
	byColumn    map[string]ir.FieldIR
	physical    map[ir.SQLIdentifier]string
	keyShapes   map[string]struct{}
	selectors   map[string]ir.KeyID
	diagnostics []ir.Diagnostic
	fragment    ModelFragment
}

// Link resolves common declarations and optional already-typed advanced
// declarations into deterministic fragments. The supplied registry must be the
// compilation-unit registry so collision checks cover every object kind.
func Link(raw ir.RawDeclIR, base ir.CompilationIR, advanced []AdvancedModelDeclarations, registry *ir.IDRegistry) Result {
	if registry == nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_ID_REGISTRY_REQUIRED", "key/index linking requires the compilation-unit ID registry", ir.SourceSpan{})}}
	}

	rawModels := make(map[string]*ir.RawModelDecl, len(raw.Models))
	var diagnostics []ir.Diagnostic
	for index := range raw.Models {
		model := &raw.Models[index]
		key := model.PackagePath + "\x00" + model.GoName
		if _, exists := rawModels[key]; exists {
			diagnostics = append(diagnostics, ir.NewError("P1_MODEL_DUPLICATE", fmt.Sprintf("raw model %s.%s is declared more than once", model.PackagePath, model.GoName), model.Span))
			continue
		}
		rawModels[key] = model
	}
	advancedByModel := make(map[ir.ModelID][]AdvancedModelDeclarations, len(advanced))
	for _, declaration := range advanced {
		advancedByModel[declaration.ModelID] = append(advancedByModel[declaration.ModelID], declaration)
	}

	models := append([]ir.ModelDeclIR(nil), base.Model.Models...)
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	fragments := make([]ModelFragment, 0, len(models))
	seenModels := make(map[ir.ModelID]struct{}, len(models))
	physicalNames := make(map[ir.SQLIdentifier]string)
	contracts := make(map[ir.ModelID]*ir.ModelContractIR, len(base.Contract.Models))
	for index := range base.Contract.Models {
		contracts[base.Contract.Models[index].ModelID] = &base.Contract.Models[index]
	}
	for _, model := range models {
		seenModels[model.ID] = struct{}{}
		key := model.Go.PackagePath + "\x00" + model.Go.Name
		linker := newModelLinker(model, contracts[model.ID], rawModels[key], registry, physicalNames)
		if linker.raw == nil {
			linker.error("P1_RAW_MODEL_MISSING", fmt.Sprintf("base model %s.%s has no RawDeclIR declaration", model.Go.PackagePath, model.Go.Name), ir.SourceSpan{})
		} else {
			linker.linkCommon()
		}
		if declarations := advancedByModel[model.ID]; len(declarations) != 0 {
			linker.linkAdvanced(mergeAdvanced(model.ID, declarations))
		}
		linker.finish()
		fragments = append(fragments, linker.fragment)
		diagnostics = append(diagnostics, linker.diagnostics...)
	}
	unknownModelIDs := make([]ir.ModelID, 0)
	for modelID := range advancedByModel {
		if _, exists := seenModels[modelID]; exists {
			continue
		}
		unknownModelIDs = append(unknownModelIDs, modelID)
	}
	sort.Slice(unknownModelIDs, func(i, j int) bool { return unknownModelIDs[i] < unknownModelIDs[j] })
	for _, modelID := range unknownModelIDs {
		declarations := advancedByModel[modelID]
		for _, declaration := range declarations {
			span := firstAdvancedSpan(declaration)
			diagnostics = append(diagnostics, ir.NewError("P1_ADVANCED_MODEL_MISSING", fmt.Sprintf("advanced declarations reference unknown model ID %s", modelID), span))
		}
	}
	sort.Slice(fragments, func(i, j int) bool { return fragments[i].ModelID < fragments[j].ModelID })
	ir.SortDiagnostics(diagnostics)
	return Result{Fragments: fragments, Diagnostics: diagnostics}
}

func newModelLinker(model ir.ModelDeclIR, contract *ir.ModelContractIR, raw *ir.RawModelDecl, registry *ir.IDRegistry, physicalNames map[ir.SQLIdentifier]string) *modelLinker {
	linker := &modelLinker{
		model: model, raw: raw, registry: registry,
		fields: make(map[ir.FieldID]ir.FieldIR), byGoName: make(map[string]ir.FieldIR), byColumn: make(map[string]ir.FieldIR),
		physical: physicalNames, keyShapes: make(map[string]struct{}), selectors: make(map[string]ir.KeyID),
		fragment: ModelFragment{ModelID: model.ID},
	}
	if contract != nil {
		for _, selector := range contract.Selectors {
			linker.selectors[selector.Name] = selector.KeyID
		}
	}
	for _, field := range model.Fields {
		linker.fields[field.ID] = field
		linker.byGoName[field.GoName] = field
		if field.Scalar != nil {
			linker.byColumn[string(field.Scalar.Column)] = field
		}
	}
	linker.reserveExistingObjects()
	return linker
}

func (linker *modelLinker) reserveExistingObjects() {
	if linker.model.PrimaryKey != nil {
		linker.physical[linker.model.PrimaryKey.PhysicalName] = "primary key"
	}
	for _, key := range linker.model.Uniques {
		linker.physical[key.PhysicalName] = "unique constraint"
	}
	for _, index := range linker.model.Indexes {
		linker.physical[index.PhysicalName] = "index"
	}
	for _, check := range linker.model.Checks {
		linker.physical[check.PhysicalName] = "check"
	}
}

func (linker *modelLinker) addGenerated(declaration GeneratedDeclaration) {
	field, exists := linker.fields[declaration.FieldID]
	if !exists {
		linker.error("P1_GENERATED_FIELD_MISSING", fmt.Sprintf("generated declaration references unknown field ID %s", declaration.FieldID), declaration.Span)
		return
	}
	if field.Scalar == nil || field.Kind == ir.FieldRelation {
		linker.error("P1_GENERATED_FIELD_TYPE", fmt.Sprintf("field %s is not a persisted scalar", field.GoName), declaration.Span)
		return
	}
	if field.Scalar.Generation != nil {
		linker.error("P1_GENERATED_DUPLICATE", fmt.Sprintf("field %s already has a generated expression", field.GoName), declaration.Span)
		return
	}
	for _, generated := range linker.fragment.Generated {
		if generated.FieldID == declaration.FieldID {
			linker.error("P1_GENERATED_DUPLICATE", fmt.Sprintf("field %s has multiple generated expressions", field.GoName), declaration.Span)
			return
		}
	}
	if field.Scalar.Default != nil || field.Scalar.Updated {
		linker.error("P1_GENERATED_WRITE_CONFLICT", fmt.Sprintf("generated field %s cannot have a default or updated behavior", field.GoName), declaration.Span)
		return
	}
	if declaration.Generation.Expr.Kind == "" {
		linker.error("P1_GENERATED_EXPRESSION_EMPTY", "generated column requires a typed expression", declaration.Span)
		return
	}
	if declaration.Generation.Storage == "" {
		declaration.Generation.Storage = ir.GeneratedStored
	} else if declaration.Generation.Storage != ir.GeneratedStored && declaration.Generation.Storage != ir.GeneratedVirtual {
		linker.error("P1_GENERATED_STORAGE", fmt.Sprintf("unknown generated storage %q", declaration.Generation.Storage), declaration.Span)
		return
	}
	if declaration.Generation.Provider == "" {
		declaration.Generation.Provider = ir.ProviderScopePortable
	}
	if !validProviderScope(declaration.Generation.Provider) {
		linker.error("P1_PROVIDER_SCOPE", fmt.Sprintf("unknown generated-column provider scope %q", declaration.Generation.Provider), declaration.Span)
		return
	}
	if !declaration.ExpressionProvenNonNull && !field.Scalar.Nullable {
		linker.error("P1_GENERATED_NULLABILITY", fmt.Sprintf("generated expression for non-null field %s may produce null", field.GoName), declaration.Span)
		return
	}
	linker.fragment.Generated = append(linker.fragment.Generated, GeneratedAssignment{FieldID: declaration.FieldID, Generation: declaration.Generation})
}

func (linker *modelLinker) validatePhysicalName(name ir.SQLIdentifier, kind string, span ir.SourceSpan) bool {
	if !identifierPattern.MatchString(string(name)) {
		linker.error("P1_PHYSICAL_NAME_INVALID", fmt.Sprintf("%s physical name %q is not an unquoted identifier", kind, name), span)
		return false
	}
	if existing, duplicate := linker.physical[name]; duplicate {
		linker.error("P1_PHYSICAL_NAME_DUPLICATE", fmt.Sprintf("%s physical name %q collides with existing %s", kind, name, existing), span)
		return false
	}
	return true
}

func (linker *modelLinker) finish() {
	if linker.fragment.Uniques == nil {
		linker.fragment.Uniques = []ir.KeyIR{}
	}
	if linker.fragment.Indexes == nil {
		linker.fragment.Indexes = []ir.IndexIR{}
	}
	if linker.fragment.Checks == nil {
		linker.fragment.Checks = []ir.CheckIR{}
	}
	if linker.fragment.Generated == nil {
		linker.fragment.Generated = []GeneratedAssignment{}
	}
	if linker.fragment.Selectors == nil {
		linker.fragment.Selectors = []ir.SelectorContractIR{}
	}
	if linker.fragment.EqualityIndexes == nil {
		linker.fragment.EqualityIndexes = []ir.EqualityIndexIR{}
	}
	sort.Slice(linker.fragment.Uniques, func(i, j int) bool { return linker.fragment.Uniques[i].ID < linker.fragment.Uniques[j].ID })
	sort.Slice(linker.fragment.Indexes, func(i, j int) bool { return linker.fragment.Indexes[i].ID < linker.fragment.Indexes[j].ID })
	sort.Slice(linker.fragment.Checks, func(i, j int) bool { return linker.fragment.Checks[i].ID < linker.fragment.Checks[j].ID })
	sort.Slice(linker.fragment.Generated, func(i, j int) bool {
		return linker.fragment.Generated[i].FieldID < linker.fragment.Generated[j].FieldID
	})
	sort.Slice(linker.fragment.Selectors, func(i, j int) bool {
		if linker.fragment.Selectors[i].Name != linker.fragment.Selectors[j].Name {
			return linker.fragment.Selectors[i].Name < linker.fragment.Selectors[j].Name
		}
		return linker.fragment.Selectors[i].KeyID < linker.fragment.Selectors[j].KeyID
	})
	sort.Slice(linker.fragment.EqualityIndexes, func(i, j int) bool {
		left, right := linker.fragment.EqualityIndexes[i], linker.fragment.EqualityIndexes[j]
		if left.FieldID != right.FieldID {
			return left.FieldID < right.FieldID
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		return equalityIdentity(left) < equalityIdentity(right)
	})
	ir.SortDiagnostics(linker.diagnostics)
}

func (linker *modelLinker) error(code, message string, span ir.SourceSpan) {
	linker.diagnostics = append(linker.diagnostics, ir.NewError(code, message, span))
}

func equalityIdentity(value ir.EqualityIndexIR) string {
	if value.KeyID != nil {
		return string(*value.KeyID)
	}
	if value.IndexID != nil {
		return string(*value.IndexID)
	}
	return ""
}

func firstAdvancedSpan(declaration AdvancedModelDeclarations) ir.SourceSpan {
	if len(declaration.Keys) != 0 {
		return declaration.Keys[0].Span
	}
	if len(declaration.Indexes) != 0 {
		return declaration.Indexes[0].Span
	}
	if len(declaration.Checks) != 0 {
		return declaration.Checks[0].Span
	}
	if len(declaration.Generated) != 0 {
		return declaration.Generated[0].Span
	}
	return ir.SourceSpan{}
}

func validProviderScope(scope ir.ProviderScope) bool {
	return scope == ir.ProviderScopePortable || scope == ir.ProviderScopeSQLite || scope == ir.ProviderScopePostgreSQL
}

func mergeAdvanced(modelID ir.ModelID, declarations []AdvancedModelDeclarations) AdvancedModelDeclarations {
	merged := AdvancedModelDeclarations{ModelID: modelID}
	for _, declaration := range declarations {
		merged.Keys = append(merged.Keys, declaration.Keys...)
		merged.Indexes = append(merged.Indexes, declaration.Indexes...)
		merged.Checks = append(merged.Checks, declaration.Checks...)
		merged.Generated = append(merged.Generated, declaration.Generated...)
	}
	return merged
}
