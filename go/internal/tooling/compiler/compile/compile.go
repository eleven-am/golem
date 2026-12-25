// Package compile composes the provider-neutral schema compiler passes.
package compile

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	analyticscontract "github.com/eleven-am/golem/go/internal/analytics/contract"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/compiler/schemaexpr"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	"github.com/eleven-am/golem/go/internal/policy/scopecontract"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/bindings"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/registry"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/surface"
	compilerconcurrency "github.com/eleven-am/golem/go/internal/tooling/compiler/concurrency"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/keyindex"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/methods"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/relation"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/resolve"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/rowversion"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/schema"
	"github.com/eleven-am/golem/go/internal/tooling/gomodfile"
)

type Config struct {
	Dir           string
	Pattern       string
	Root          string
	PreviousModel *ir.ModelIR
}

type Result struct {
	Compilation         *ir.CompilationIR          `json:"compilation,omitempty"`
	ModelFingerprint    ir.Fingerprint             `json:"modelFingerprint,omitempty"`
	ContractFingerprint ir.Fingerprint             `json:"contractFingerprint,omitempty"`
	Packages            []modelcodegen.PackageSpec `json:"-"`
	ModulePath          string                     `json:"-"`
	ModuleDir           string                     `json:"-"`
	GraphQL             bool                       `json:"-"`
	Diagnostics         []ir.Diagnostic            `json:"diagnostics"`
	// NestedWriteSources records which declaration decided each relation
	// field's nested write level; set only on a successful compile.
	NestedWriteSources map[ir.FieldID]resolve.LevelSource `json:"-"`
}

// Compile runs the accepted P1 passes using one generation-unit ID registry.
// An error result never exposes a partially accepted CompilationIR.
func Compile(ctx context.Context, config Config) Result {
	extracted := schema.Extract(ctx, schema.Config{Dir: config.Dir, Pattern: config.Pattern, Root: config.Root})
	if len(extracted.Diagnostics) != 0 {
		diagnostics := make([]ir.Diagnostic, len(extracted.Diagnostics))
		for index, diagnostic := range extracted.Diagnostics {
			diagnostics[index] = ir.NewError(diagnostic.Code, diagnostic.Message, diagnostic.Span)
		}
		ir.SortDiagnostics(diagnostics)
		return Result{Diagnostics: diagnostics}
	}
	if config.PreviousModel != nil {
		if _, err := ir.CanonicalModel(*config.PreviousModel); err != nil {
			return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_PREVIOUS_MODEL_INVALID", "previous reviewed ModelIR is invalid: "+err.Error(), extracted.Raw.Root.Span)}}
		}
	}
	prepared, renameDiagnostics := resolve.ApplyReviewedIdentities(extracted.Raw, config.PreviousModel)
	if len(renameDiagnostics) != 0 {
		return Result{Diagnostics: renameDiagnostics}
	}
	return compileWithMethods(ctx, prepared, extracted.Packages, config.Dir)
}

const surfaceAttempts = 2

var interpretMethods = methods.Interpret

func compileWithMethods(ctx context.Context, raw ir.RawDeclIR, metadata []schema.PackageMetadata, dir string) Result {
	result, candidate := compileMethodsAttempt(ctx, raw, metadata, dir, nil, nil)
	if candidate == nil {
		return result
	}
	moduleDir := dir
	if len(metadata) != 0 && metadata[0].ModuleDir != "" {
		moduleDir = metadata[0].ModuleDir
	}
	buildFlags, cleanup, err := gomodfile.IsolatedBuildFlags(ctx, moduleDir, nil)
	if err != nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_METHOD_LOAD", err.Error(), raw.Root.Span)}}
	}
	compiled := compileAgainstSurface(ctx, raw, metadata, dir, candidate, buildFlags)
	if err := cleanup(); err != nil {
		compiled.Diagnostics = append(compiled.Diagnostics, ir.NewError("P1_METHOD_LOAD", err.Error(), raw.Root.Span))
	}
	return compiled
}

// compileAgainstSurface recompiles the declarations against the generated
// surface of candidate, loading with buildFlags, until the surface is stable,
// and returns that compilation or the first failed one. It fails with
// P1_METHOD_SURFACE_UNSTABLE when the surface still changes after
// surfaceAttempts.
func compileAgainstSurface(ctx context.Context, raw ir.RawDeclIR, metadata []schema.PackageMetadata, dir string, candidate *ir.CompilationIR, buildFlags []string) Result {
	for attempt := 0; attempt < surfaceAttempts; attempt++ {
		retried, _ := compileMethodsAttempt(ctx, raw, metadata, dir, candidate, buildFlags)
		if hasErrors(retried.Diagnostics) || retried.Compilation == nil {
			return retried
		}
		stable, err := sameSurface(*candidate, *retried.Compilation, retried.Packages, raw.Root.WithoutGraphQL)
		if err != nil {
			return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_METHOD_EMIT", err.Error(), raw.Root.Span)}}
		}
		if stable {
			return retried
		}
		candidate = retried.Compilation
	}
	return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_METHOD_SURFACE_UNSTABLE", "the generated surface the declarations produce changes each time they are type-checked against it", raw.Root.Span)}}
}

func compileMethodsAttempt(ctx context.Context, raw ir.RawDeclIR, metadata []schema.PackageMetadata, dir string, surfaceFrom *ir.CompilationIR, buildFlags []string) (Result, *ir.CompilationIR) {
	resolved := resolve.Base(raw)
	diagnostics := append([]ir.Diagnostic(nil), resolved.Diagnostics...)
	var nestedWriteSources map[ir.FieldID]resolve.LevelSource
	shapes := relation.Result{}
	if !hasErrors(diagnostics) {
		shapes = relation.Prelink(raw, resolved.Compilation.Model, resolved.IDs)
		diagnostics = append(diagnostics, shapes.Diagnostics...)
		if !hasErrors(shapes.Diagnostics) {
			diagnostics = append(diagnostics, relation.ApplyFragments(&resolved.Compilation.Model, shapes.Relations, shapes.Fragments)...)
		}
	}
	populateContractFields(raw, &resolved.Compilation)
	specs := make([]modelcodegen.PackageSpec, 0, len(metadata))
	modulePath := ""
	moduleDir := ""
	for _, item := range metadata {
		specs = append(specs, modelcodegen.PackageSpec{ImportPath: item.ImportPath, PackageName: item.Name, Directory: item.Directory})
		if modulePath == "" {
			modulePath = item.ModulePath
			moduleDir = item.ModuleDir
		} else if item.ModulePath != modulePath {
			diagnostics = append(diagnostics, ir.NewError("P1_METHOD_MODULE_MISMATCH", fmt.Sprintf("registered package %s belongs to module %s, expected %s", item.ImportPath, item.ModulePath, modulePath), raw.Root.Span))
		}
	}
	var interpreted methods.Result
	var typeErrors []ir.Diagnostic
	var beforeInterpretation []ir.Diagnostic
	if !hasErrors(diagnostics) {
		bootstrap, bootstrapDiagnostics := methodBootstrap(raw, resolved.Compilation, specs, surfaceFrom)
		diagnostics = append(diagnostics, bootstrapDiagnostics...)
		if hasErrors(diagnostics) {
			return finishWithMetadata(raw, resolved.Compilation, diagnostics, nestedWriteSources, specs, modulePath, moduleDir), nil
		}
		beforeInterpretation = append([]ir.Diagnostic(nil), diagnostics...)
		interpreted = interpretMethods(ctx, methods.Config{Dir: dir, ModulePath: modulePath, Compilation: resolved.Compilation, Packages: specs, Bootstrap: bootstrap, Registry: schemaexpr.NewRegistry(), IDRegistry: resolved.IDs, TolerateTypeErrors: surfaceFrom == nil, BuildFlags: buildFlags})
		resolved.Compilation.Contract.ExtensionReceivers = append([]ir.GoNamedTypeIR(nil), interpreted.ExtensionReceivers...)
		declared := interpreted.Diagnostics
		if surfaceFrom == nil {
			declared = nil
			for _, diagnostic := range interpreted.Diagnostics {
				if diagnostic.Severity == ir.SeverityError && diagnostic.Code == methods.TypeCheckCode {
					typeErrors = append(typeErrors, diagnostic)
				} else {
					declared = append(declared, diagnostic)
				}
			}
		}
		diagnostics = append(diagnostics, declared...)
		if !hasErrors(declared) {
			resolved.Compilation.Model.Extensions = append(resolved.Compilation.Model.Extensions, interpreted.Extensions...)
		}
	}
	if !hasErrors(diagnostics) {
		keys := keyindex.Link(raw, resolved.Compilation, interpreted.Advanced, resolved.IDs)
		diagnostics = append(diagnostics, keys.Diagnostics...)
		if !hasErrors(keys.Diagnostics) {
			diagnostics = append(diagnostics, keyindex.ApplyFragments(&resolved.Compilation, keys.Fragments)...)
		}
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, relation.Validate(resolved.Compilation.Model, shapes.Relations)...)
		diagnostics = append(diagnostics, applyRelationOptions(&resolved.Compilation.Model, interpreted.RelationOptions)...)
		diagnostics = append(diagnostics, relation.ApplyForeignKeyIndexes(&resolved.Compilation.Model, resolved.IDs)...)
	}
	populateContractFields(raw, &resolved.Compilation)
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, compilerconcurrency.Apply(&resolved.Compilation, interpreted.OptimisticConcurrency)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, analyticscontract.Normalize(&resolved.Compilation, interpreted.AnalyticsModels)...)
	}
	if !hasErrors(diagnostics) && raw.Root.WithoutGraphQL {
		diagnostics = append(diagnostics, disabledGraphQLExtensions(interpreted)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, graphqlcontract.Normalize(&resolved.Compilation, interpreted.GraphQLModels)...)
	}
	if !hasErrors(diagnostics) {
		var nestedDiagnostics []ir.Diagnostic
		nestedWriteSources, nestedDiagnostics = resolve.NestedWrites(raw, &resolved.Compilation, modelNestedWriteLevels(interpreted.GraphQLModels))
		diagnostics = append(diagnostics, nestedDiagnostics...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, scopecontract.Normalize(&resolved.Compilation, interpreted.ScopeTemplates)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, scopecontract.NormalizeFacts(&resolved.Compilation, interpreted.FactTemplates)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, rowversion.Apply(&resolved.Compilation)...)
	}
	if !hasErrors(diagnostics) {
		// Publish transport definitions together with their declarations. Base
		// model normalization validates the contract it receives; a synthetic
		// page definition without its owning PageQuery is an invalid contract.
		resolved.Compilation.Contract.GraphQLTypes = interpreted.GraphQLTypes
		diagnostics = append(diagnostics, graphqlextension.Normalize(&resolved.Compilation, interpreted.GraphQLComputed, interpreted.GraphQLCustom)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, graphqlextension.AddSemanticSearchOperations(&resolved.Compilation)...)
	}
	if !hasErrors(diagnostics) && len(interpreted.TxOperations) != 0 {
		resolved.Compilation.Contract.TxOperations = make([]ir.TxOperationContractIR, len(interpreted.TxOperations))
		for index, declaration := range interpreted.TxOperations {
			resolved.Compilation.Contract.TxOperations[index] = declaration.Operation
		}
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, graphqlextension.AddFullTextSearchOperations(&resolved.Compilation)...)
	}
	if len(typeErrors) != 0 {
		if hasErrors(diagnostics) {
			return finishWithMetadata(raw, resolved.Compilation, diagnostics, nestedWriteSources, specs, modulePath, moduleDir), nil
		}
		finished := finish(raw, resolved.Compilation, diagnostics)
		if finished.Compilation == nil {
			return finishWithMetadata(raw, resolved.Compilation, finished.Diagnostics, nestedWriteSources, specs, modulePath, moduleDir), nil
		}
		return finishWithMetadata(raw, resolved.Compilation, append(beforeInterpretation, typeErrors...), nestedWriteSources, specs, modulePath, moduleDir), finished.Compilation
	}
	return finishWithMetadata(raw, resolved.Compilation, diagnostics, nestedWriteSources, specs, modulePath, moduleDir), nil
}

func methodBootstrap(raw ir.RawDeclIR, compilation ir.CompilationIR, specs []modelcodegen.PackageSpec, surfaceFrom *ir.CompilationIR) (modelcodegen.Result, []ir.Diagnostic) {
	appPackage, appFound := packageSpec(specs, compilation.Model.Schema.PackagePath)
	if surfaceFrom != nil {
		if !appFound {
			return modelcodegen.Result{}, []ir.Diagnostic{ir.NewError("P1_METHOD_REGISTRY_SHELL_PACKAGE", fmt.Sprintf("schema-root application package %q is unavailable", compilation.Model.Schema.PackagePath), raw.Root.Span)}
		}
		bootstrap, err := surface.Emit(surface.Request{Compilation: *surfaceFrom, Packages: specs, AppPackage: appPackage, WithoutGraphQL: raw.Root.WithoutGraphQL})
		if err != nil {
			return modelcodegen.Result{}, []ir.Diagnostic{ir.NewError("P1_METHOD_EMIT", err.Error(), raw.Root.Span)}
		}
		shells, err := bindings.EmitShells(bindings.Request{Compilation: *surfaceFrom, Packages: specs})
		if err != nil {
			return modelcodegen.Result{}, []ir.Diagnostic{ir.NewError("P1_METHOD_BINDING_SHELL_EMIT", err.Error(), raw.Root.Span)}
		}
		for _, shell := range shells {
			bootstrap.Files = append(bootstrap.Files, modelcodegen.File{ImportPath: shell.ImportPath, PackageName: shell.PackageName, Path: shell.Path, Source: shell.Source})
		}
		return bootstrap, nil
	}
	bootstrap, err := modelcodegen.Emit(modelcodegen.Request{Compilation: compilation, Packages: specs})
	if err != nil {
		return modelcodegen.Result{}, []ir.Diagnostic{ir.NewError("P1_METHOD_EMIT", err.Error(), raw.Root.Span)}
	}
	var diagnostics []ir.Diagnostic
	shells, shellErr := bindings.EmitShells(bindings.Request{Compilation: compilation, Packages: specs})
	if shellErr != nil {
		diagnostics = append(diagnostics, ir.NewError("P1_METHOD_BINDING_SHELL_EMIT", shellErr.Error(), raw.Root.Span))
	} else {
		for _, shell := range shells {
			bootstrap.Files = append(bootstrap.Files, modelcodegen.File{ImportPath: shell.ImportPath, PackageName: shell.PackageName, Path: shell.Path, Source: shell.Source})
		}
	}
	if !appFound {
		diagnostics = append(diagnostics, ir.NewError("P1_METHOD_REGISTRY_SHELL_PACKAGE", fmt.Sprintf("schema-root application package %q is unavailable", compilation.Model.Schema.PackagePath), raw.Root.Span))
		return bootstrap, diagnostics
	}
	shell, shellErr := registry.EmitShell(registry.ShellRequest{AppPackage: appPackage, Actor: compilation.Model.Schema.Actor, Model: compilation.Model, Contract: compilation.Contract, DeclarationDiscovery: true})
	if shellErr != nil {
		diagnostics = append(diagnostics, ir.NewError("P1_METHOD_REGISTRY_SHELL_EMIT", shellErr.Error(), raw.Root.Span))
		return bootstrap, diagnostics
	}
	bootstrap.Files = append(bootstrap.Files, modelcodegen.File{ImportPath: shell.ImportPath, PackageName: shell.PackageName, Path: shell.Path, Source: shell.Source})
	return bootstrap, diagnostics
}

func sameSurface(left, right ir.CompilationIR, specs []modelcodegen.PackageSpec, withoutGraphQL bool) (bool, error) {
	emit := func(compilation ir.CompilationIR) (modelcodegen.Result, error) {
		appPackage, found := packageSpec(specs, compilation.Model.Schema.PackagePath)
		if !found {
			return modelcodegen.Result{}, fmt.Errorf("schema-root application package %q is unavailable", compilation.Model.Schema.PackagePath)
		}
		return surface.Emit(surface.Request{Compilation: compilation, Packages: specs, AppPackage: appPackage, WithoutGraphQL: withoutGraphQL})
	}
	first, err := emit(left)
	if err != nil {
		return false, err
	}
	second, err := emit(right)
	if err != nil {
		return false, err
	}
	if len(first.Files) != len(second.Files) {
		return false, nil
	}
	for index := range first.Files {
		if first.Files[index].Path != second.Files[index].Path || !bytes.Equal(first.Files[index].Source, second.Files[index].Source) {
			return false, nil
		}
	}
	return true, nil
}

func packageSpec(specs []modelcodegen.PackageSpec, importPath string) (modelcodegen.PackageSpec, bool) {
	for _, spec := range specs {
		if spec.ImportPath == importPath {
			return spec, true
		}
	}
	return modelcodegen.PackageSpec{}, false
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

// CompileRaw composes the semantic passes for an already extracted source IR.
// It is useful for deterministic tests and callers with a cached syntax pass.
func CompileRaw(raw ir.RawDeclIR) Result {
	return CompileRawWithPrevious(raw, nil)
}

// CompileRawWithPrevious is the source-independent history-aware compiler
// entrypoint used by deterministic rename tests and cached extraction callers.
func CompileRawWithPrevious(raw ir.RawDeclIR, previous *ir.ModelIR) Result {
	if previous != nil {
		if _, err := ir.CanonicalModel(*previous); err != nil {
			return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_PREVIOUS_MODEL_INVALID", "previous reviewed ModelIR is invalid: "+err.Error(), raw.Root.Span)}}
		}
	}
	prepared, identityDiagnostics := resolve.ApplyReviewedIdentities(raw, previous)
	if hasErrors(identityDiagnostics) {
		return Result{Diagnostics: identityDiagnostics}
	}
	raw = prepared
	resolved := resolve.Base(raw)
	diagnostics := append([]ir.Diagnostic(nil), resolved.Diagnostics...)
	var nestedWriteSources map[ir.FieldID]resolve.LevelSource
	if !hasErrors(diagnostics) {
		keys := keyindex.Link(raw, resolved.Compilation, nil, resolved.IDs)
		diagnostics = append(diagnostics, keys.Diagnostics...)
		if !hasErrors(keys.Diagnostics) {
			diagnostics = append(diagnostics, keyindex.ApplyFragments(&resolved.Compilation, keys.Fragments)...)
		}
	}
	if !hasErrors(diagnostics) {
		relations := relation.Link(raw, resolved.Compilation.Model, resolved.IDs)
		diagnostics = append(diagnostics, relations.Diagnostics...)
		if !hasErrors(relations.Diagnostics) {
			diagnostics = append(diagnostics, relation.ApplyFragments(&resolved.Compilation.Model, relations.Relations, relations.Fragments)...)
		}
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, relation.ApplyForeignKeyIndexes(&resolved.Compilation.Model, resolved.IDs)...)
	}
	if !hasErrors(diagnostics) {
		populateContractFields(raw, &resolved.Compilation)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, graphqlcontract.Normalize(&resolved.Compilation, nil)...)
	}
	if !hasErrors(diagnostics) {
		var nestedDiagnostics []ir.Diagnostic
		nestedWriteSources, nestedDiagnostics = resolve.NestedWrites(raw, &resolved.Compilation, nil)
		diagnostics = append(diagnostics, nestedDiagnostics...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, rowversion.Apply(&resolved.Compilation)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, graphqlextension.AddSemanticSearchOperations(&resolved.Compilation)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, graphqlextension.AddFullTextSearchOperations(&resolved.Compilation)...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, validateComplete(resolved.Compilation)...)
	}
	if hasErrors(diagnostics) {
		ir.SortDiagnostics(diagnostics)
		return Result{Diagnostics: diagnostics}
	}

	compilation, err := canonicalCompilation(resolved.Compilation)
	if err != nil {
		diagnostic := ir.NewError("P1_CANONICALIZATION_FAILED", err.Error(), raw.Root.Span)
		return Result{Diagnostics: []ir.Diagnostic{diagnostic}}
	}
	modelFingerprint, err := ir.ModelFingerprint(compilation.Model)
	if err != nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_MODEL_FINGERPRINT_FAILED", err.Error(), raw.Root.Span)}}
	}
	contractFingerprint, err := ir.ContractFingerprint(compilation.Contract)
	if err != nil {
		return Result{Diagnostics: []ir.Diagnostic{ir.NewError("P1_CONTRACT_FINGERPRINT_FAILED", err.Error(), raw.Root.Span)}}
	}
	return Result{Compilation: &compilation, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint, GraphQL: !raw.Root.WithoutGraphQL, Diagnostics: []ir.Diagnostic{}, NestedWriteSources: nestedWriteSources}
}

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
