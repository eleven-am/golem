// Package compile composes the provider-neutral schema compiler passes.
package compile

import (
	"context"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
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
	ModelDocumentation  []schema.ModelDocumentation      `json:"-"`
	EnumDocumentation   []schema.EnumDocumentation       `json:"-"`
	Descriptions        []ir.Description                 `json:"-"`
	MCPModels           []ModelMCPExposure               `json:"-"`
	MCPCustom           []methods.MCPCustomOperation     `json:"-"`
	MCPTypes            []ir.GraphQLTypeDefinitionIR     `json:"-"`
	MCPTypeDescriptions []ir.Description                 `json:"-"`
	Compilation         *ir.CompilationIR                `json:"compilation,omitempty"`
	ModelFingerprint    ir.Fingerprint                   `json:"modelFingerprint,omitempty"`
	ContractFingerprint ir.Fingerprint                   `json:"contractFingerprint,omitempty"`
	Packages            []modelcodegen.PackageSpec       `json:"-"`
	ModulePath          string                           `json:"-"`
	ModuleDir           string                           `json:"-"`
	GraphQL             bool                             `json:"-"`
	Diagnostics         []ir.Diagnostic                  `json:"diagnostics"`
	MCPDocuments        []methods.MCPDocumentDeclaration `json:"-"`
	// NestedWriteSources records which declaration decided each relation
	// field's nested write level; set only on a successful compile.
	NestedWriteSources map[ir.FieldID]resolve.LevelSource `json:"-"`
}

// DeclaresMCP reports whether source declarations request MCP tools.
func (result Result) DeclaresMCP() bool {
	return len(result.MCPDocuments)+len(result.MCPCustom)+len(result.MCPModels) != 0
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
	compiled := compileWithMethods(ctx, prepared, extracted.Packages, config.Dir)
	if compiled.Compilation != nil {
		compiled.ModelDocumentation = extracted.ModelDocumentation
		compiled.EnumDocumentation = extracted.EnumDocumentation
	}
	return compiled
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
