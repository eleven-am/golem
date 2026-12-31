package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/bindings"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/clientmanifest"
	eventcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/event"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/registry"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/surface"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/gomodfile"
	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
	"github.com/eleven-am/golem/go/internal/tooling/scratch"
	"golang.org/x/tools/go/packages"
)

// Analysis holds the outcome of every Build stage before artifact emission.
type Analysis struct {
	documentationDiagnostics []ir.Diagnostic
	request                  Request
	compiled                 compile.Result
	compilation              ir.CompilationIR
	entries                  []bindings.Entry
	providers                []ProviderResult
	modelFingerprint         ir.Fingerprint
	contractFingerprint      ir.Fingerprint
	generatorVersion         string
	templateABI              string
	graphqlSchema            *graphqlschema.Document
	mcpExposure              *mcpExposure
}

func build(ctx context.Context, request Request) (Result, error) {
	analysis, err := analyze(ctx, request)
	if err != nil {
		return Result{}, err
	}
	return analysis.build(ctx, request.ReviewedMigrations)
}

// analyze compiles request and returns its analysis. It checks the pinned Go
// toolchain before compiling, so an unusable Go is reported once, as its own
// error, instead of through every go command the compiler would run.
func analyze(ctx context.Context, request Request) (*Analysis, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := gotoolchain.PinnedEnvironment(nil); err != nil {
		return nil, err
	}
	compiled := compile.Compile(ctx, request.Compile)
	if len(compiled.Diagnostics) != 0 {
		return nil, diagnosticsError(compiled.Diagnostics)
	}
	if compiled.Compilation == nil || compiled.ModuleDir == "" || compiled.ModulePath == "" {
		return nil, fmt.Errorf("generation compile returned incomplete package metadata")
	}
	appPackage, err := resolveAppPackage(request.AppPackage, compiled)
	if err != nil {
		return nil, err
	}
	request.AppPackage = appPackage

	compilation := *compiled.Compilation
	discovered, err := discoverBindings(ctx, request, compiled, compilation)
	if err != nil {
		return nil, err
	}
	if len(discovered.Diagnostics) != 0 {
		return nil, diagnosticsError(discovered.Diagnostics)
	}
	compilation.Contract.Methods = mergeBindingMethods(compilation.Contract.Methods, discovered.Methods)
	if diagnostics := graphqlcontract.ValidateHookOwnedMethods(compilation); len(diagnostics) != 0 {
		return nil, diagnosticsError(diagnostics)
	}
	if compiled.GraphQL {
		if diagnostics := graphqlcontract.ValidateInternalFields(compilation); len(diagnostics) != 0 {
			return nil, diagnosticsError(diagnostics)
		}
	}
	canonicalContract, err := canonicalContract(compilation.Contract)
	if err != nil {
		return nil, fmt.Errorf("canonicalize discovered contract: %w", err)
	}
	compilation.Contract = canonicalContract
	modelFingerprint, err := ir.ModelFingerprint(compilation.Model)
	if err != nil {
		return nil, fmt.Errorf("fingerprint final model: %w", err)
	}
	if modelFingerprint != compiled.ModelFingerprint {
		return nil, fmt.Errorf("typed binding discovery changed persisted ModelIR")
	}
	contractFingerprint, err := ir.ContractFingerprint(compilation.Contract)
	if err != nil {
		return nil, fmt.Errorf("fingerprint discovered contract: %w", err)
	}

	providers, err := lowerProviders(ctx, compilation.Model, request.Lowerers, request.LowerOptions)
	if err != nil {
		return nil, err
	}
	generatorVersion := request.GeneratorVersion
	if generatorVersion == "" {
		generatorVersion = manifest.GeneratorVersion
	}
	templateABI := request.TemplateABIVersion
	if templateABI == "" {
		templateABI = manifest.TemplateABIVersion
	}
	var graphqlSchema *graphqlschema.Document
	privateExposure, privateDiagnostics, err := compileMCPExposure(compiled, compilation)
	if err != nil {
		return nil, err
	}
	documentationDiagnostics := mergeDocumentationDiagnostics(
		graphqlschema.ValidateDescriptions(compile.MCPDescriptions(compiled, compilation)),
		privateDiagnostics,
	)
	if compiled.GraphQL {
		document, err := graphqlschema.Build(compilation)
		if err != nil {
			return nil, fmt.Errorf("emit GraphQL schema: %w", err)
		}
		document, publicDiagnostics, err := graphqlschema.Describe(document, compile.GraphQLDescriptions(compiled, compilation))
		if err != nil {
			return nil, fmt.Errorf("render GraphQL descriptions: %w", err)
		}
		documentationDiagnostics = mergeDocumentationDiagnostics(publicDiagnostics, documentationDiagnostics)
		graphqlSchema = &document
		if request.GraphQLExecutables == nil {
			request.GraphQLExecutables = &graphqlcodegen.ExecutableCache{}
		}
	}
	request.ReviewedMigrations = nil
	return &Analysis{
		request: request, compiled: compiled, compilation: compilation, documentationDiagnostics: documentationDiagnostics,
		entries: append([]bindings.Entry(nil), discovered.Entries...), providers: providers,
		modelFingerprint: modelFingerprint, contractFingerprint: contractFingerprint,
		generatorVersion: generatorVersion, templateABI: templateABI, graphqlSchema: graphqlSchema, mcpExposure: privateExposure,
	}, nil
}

func (analysis *Analysis) build(ctx context.Context, reviewed []ReviewedMigration) (Result, error) {
	compiled, request, compilation := analysis.compiled, analysis.request, analysis.compilation
	providers, modelFingerprint, contractFingerprint := analysis.providers, analysis.modelFingerprint, analysis.contractFingerprint
	generatorVersion, templateABI := analysis.generatorVersion, analysis.templateABI
	migrationDocuments, err := reviewedMigrationDocuments(reviewed, providers, compilation.Model, modelFingerprint)
	if err != nil {
		return Result{}, err
	}
	mcpArtifacts, err := analysis.emitMCPArtifacts()
	if err != nil {
		return Result{}, fmt.Errorf("compile MCP catalog: %w", err)
	}
	emit := func(digest string) ([]manifest.Artifact, error) {
		artifacts, err := emitArtifacts(compiled, request, compilation, analysis.entries, providers, migrationDocuments, modelFingerprint, contractFingerprint, digest, generatorVersion, templateABI, analysis.graphqlSchema, len(mcpArtifacts) != 0)
		if err != nil {
			return nil, err
		}
		return append(artifacts, mcpArtifacts...), nil
	}
	provisionalArtifacts, err := emit(strings.Repeat("0", 64))
	if err != nil {
		return Result{}, err
	}
	provisional, err := buildManifest(modelFingerprint, contractFingerprint, providers, migrationDocuments, provisionalArtifacts, generatorVersion, templateABI)
	if err != nil {
		return Result{}, err
	}
	finalArtifacts, err := emit(provisional.GenerationDigest)
	if err != nil {
		return Result{}, err
	}
	prospective, err := buildManifest(modelFingerprint, contractFingerprint, providers, migrationDocuments, finalArtifacts, generatorVersion, templateABI)
	if err != nil {
		return Result{}, err
	}
	if prospective.GenerationDigest != provisional.GenerationDigest {
		return Result{}, fmt.Errorf("generation digest changed after stamping final artifacts")
	}
	if err := compileProspective(ctx, compiled, request, prospective.Artifacts); err != nil {
		return Result{}, err
	}
	return Result{
		Prospective: prospective, Compilation: compilation, ModelFingerprint: modelFingerprint,
		ContractFingerprint: contractFingerprint, ModulePath: compiled.ModulePath, ModuleDir: compiled.ModuleDir,
		Bindings: append([]bindings.Entry(nil), analysis.entries...), Providers: append([]ProviderResult(nil), providers...),
		GraphQLSchema: analysis.graphqlSchema, NestedWriteSources: compiled.NestedWriteSources,
	}, nil
}

var bindingDiscovery = bindings.DiscoverAndEmit

func discoverBindings(ctx context.Context, request Request, compiled compile.Result, compilation ir.CompilationIR) (bindings.Result, error) {
	bootstrap, err := modelcodegen.Emit(modelcodegen.Request{Compilation: compilation, Packages: compiled.Packages, GolemImportPath: request.GolemImportPath})
	if err != nil {
		return bindings.Result{}, fmt.Errorf("emit model bootstrap: %w", err)
	}
	registryShell, err := registry.EmitShell(registry.ShellRequest{
		AppPackage: request.AppPackage, Actor: compilation.Model.Schema.Actor, Model: compilation.Model,
		Contract: compilation.Contract, GolemImportPath: request.GolemImportPath,
		MCP: len(compiled.MCPDocuments)+len(compiled.MCPCustom)+len(compiled.MCPModels) != 0,
	})
	if err != nil {
		return bindings.Result{}, fmt.Errorf("emit registry bootstrap: %w", err)
	}
	bootstrap.Files = append(bootstrap.Files, modelcodegen.File{ImportPath: registryShell.ImportPath, PackageName: registryShell.PackageName, Path: registryShell.Path, Source: registryShell.Source})
	discovery := bindings.DiscoveryRequest{
		Dir: request.Compile.Dir, ModulePath: compiled.ModulePath, Env: request.Env,
		Compilation: compilation, Packages: compiled.Packages, ModelBootstrap: bootstrap,
		GolemImportPath: request.GolemImportPath,
	}
	discovered := bindingDiscovery(ctx, discovery)
	if !onlyBindingTypeErrors(discovered.Diagnostics) {
		return discovered, nil
	}
	discovery.ModelBootstrap, err = surface.Emit(surface.Request{Compilation: compilation, Packages: compiled.Packages, AppPackage: request.AppPackage, GolemImportPath: request.GolemImportPath, WithoutGraphQL: !compiled.GraphQL})
	if err != nil {
		return bindings.Result{}, fmt.Errorf("emit generated surface: %w", err)
	}
	buildFlags, cleanup, err := gomodfile.IsolatedBuildFlags(ctx, compiled.ModuleDir, request.Env)
	if err != nil {
		return bindings.Result{}, err
	}
	discovery.BuildFlags = buildFlags
	discovered = bindingDiscovery(ctx, discovery)
	if err := cleanup(); err != nil {
		return bindings.Result{}, err
	}
	return discovered, nil
}

func onlyBindingTypeErrors(diagnostics []ir.Diagnostic) bool {
	if len(diagnostics) == 0 {
		return false
	}
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == ir.SeverityError && diagnostic.Code != bindings.TypeCheckCode {
			return false
		}
	}
	return true
}

func diagnosticsError(diagnostics []ir.Diagnostic) error {
	values := append([]ir.Diagnostic(nil), diagnostics...)
	ir.SortDiagnostics(values)
	return &DiagnosticsError{Diagnostics: values}
}

func resolveAppPackage(app modelcodegen.PackageSpec, compiled compile.Result) (modelcodegen.PackageSpec, error) {
	if app == (modelcodegen.PackageSpec{}) {
		var matches []modelcodegen.PackageSpec
		for _, spec := range compiled.Packages {
			if spec.ImportPath == compiled.Compilation.Model.Schema.PackagePath {
				matches = append(matches, spec)
			}
		}
		if len(matches) != 1 {
			return modelcodegen.PackageSpec{}, fmt.Errorf("schema-root application package %q resolved to %d package specifications", compiled.Compilation.Model.Schema.PackagePath, len(matches))
		}
		app = matches[0]
	}
	if app.ImportPath == "" || !token.IsIdentifier(app.PackageName) || app.Directory == "" {
		return modelcodegen.PackageSpec{}, fmt.Errorf("generation requires a complete application package specification")
	}
	appDir, err := filepath.Abs(app.Directory)
	if err != nil {
		return modelcodegen.PackageSpec{}, err
	}
	moduleDir, err := filepath.Abs(compiled.ModuleDir)
	if err != nil {
		return modelcodegen.PackageSpec{}, err
	}
	relative, err := filepath.Rel(moduleDir, appDir)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return modelcodegen.PackageSpec{}, fmt.Errorf("application package directory is outside the compiled module")
	}
	expectedPath := compiled.ModulePath
	if relative != "." {
		expectedPath += "/" + filepath.ToSlash(relative)
	}
	if app.ImportPath != expectedPath {
		return modelcodegen.PackageSpec{}, fmt.Errorf("application package path %q does not match directory identity %q", app.ImportPath, expectedPath)
	}
	for _, spec := range compiled.Packages {
		if spec.ImportPath == app.ImportPath && spec.PackageName != app.PackageName {
			return modelcodegen.PackageSpec{}, fmt.Errorf("application package name %q does not match loaded package name %q", app.PackageName, spec.PackageName)
		}
	}
	return app, nil
}

func mergeBindingMethods(existing, replacement []ir.AttachedMethodIR) []ir.AttachedMethodIR {
	result := make([]ir.AttachedMethodIR, 0, len(existing)+len(replacement))
	for _, method := range existing {
		if method.Kind != string(bindings.BindingPolicy) && method.Kind != string(bindings.BindingHook) {
			result = append(result, method)
		}
	}
	result = append(result, replacement...)
	return result
}

func canonicalContract(contract ir.ContractIR) (ir.ContractIR, error) {
	encoded, err := ir.CanonicalContract(contract)
	if err != nil {
		return ir.ContractIR{}, err
	}
	var result ir.ContractIR
	if err := json.Unmarshal(encoded, &result); err != nil {
		return ir.ContractIR{}, err
	}
	return result, nil
}

func lowerProviders(ctx context.Context, model ir.ModelIR, lowerers []physical.Lowerer, options []ProviderOptions) ([]ProviderResult, error) {
	byProvider := map[ir.Provider]physical.Lowerer{}
	for _, lowerer := range lowerers {
		if lowerer == nil {
			return nil, fmt.Errorf("generation lowerer is nil")
		}
		provider := lowerer.Manifest().Provider
		if provider == "" || byProvider[provider] != nil {
			return nil, fmt.Errorf("generation has empty or duplicate lowerer provider %q", provider)
		}
		byProvider[provider] = lowerer
	}
	optionByProvider := map[ir.Provider]physical.LowerOptions{}
	for _, option := range options {
		if option.Provider == "" {
			return nil, fmt.Errorf("generation has lower options without a provider")
		}
		if _, duplicate := optionByProvider[option.Provider]; duplicate {
			return nil, fmt.Errorf("generation has duplicate lower options for %s", option.Provider)
		}
		optionByProvider[option.Provider] = option.Options
	}
	targets := append([]ir.Provider(nil), model.Providers...)
	sort.Slice(targets, func(i, j int) bool { return targets[i] < targets[j] })
	declared := make(map[ir.Provider]bool, len(targets))
	for _, provider := range targets {
		declared[provider] = true
	}
	for provider := range optionByProvider {
		if !declared[provider] {
			return nil, fmt.Errorf("generation has lower options for undeclared provider %s", provider)
		}
	}
	result := make([]ProviderResult, 0, len(targets))
	for _, provider := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lowerer := byProvider[provider]
		if lowerer == nil {
			return nil, fmt.Errorf("generation has no lowerer for declared provider %s", provider)
		}
		schema, err := lowerer.Lower(ctx, model, optionByProvider[provider])
		if err != nil {
			return nil, fmt.Errorf("lower provider %s: %w", provider, err)
		}
		normalized, err := physical.Normalize(schema)
		if err != nil {
			return nil, fmt.Errorf("normalize provider %s: %w", provider, err)
		}
		expectedProvider, err := normalizedProviderManifest(lowerer.Manifest(), normalized.Namespace)
		if err != nil {
			return nil, fmt.Errorf("normalize lowerer %s manifest: %w", provider, err)
		}
		if !reflect.DeepEqual(normalized.Provider, expectedProvider) || normalized.Provider.Provider != provider {
			return nil, fmt.Errorf("lowerer %s returned a schema with inconsistent provider manifest", provider)
		}
		fingerprint, err := physical.PhysicalFingerprint(normalized)
		if err != nil {
			return nil, fmt.Errorf("fingerprint provider %s: %w", provider, err)
		}
		systemFingerprint, err := physical.SystemFingerprint(normalized.Provider, normalized.System)
		if err != nil {
			return nil, fmt.Errorf("fingerprint provider %s system schema: %w", provider, err)
		}
		result = append(result, ProviderResult{Provider: normalized.Provider, Schema: normalized, Fingerprint: ir.Fingerprint(fingerprint.String()), SystemFingerprint: ir.Fingerprint(systemFingerprint.String())})
	}
	return result, nil
}

func normalizedProviderManifest(provider physical.ProviderManifest, namespace physical.Namespace) (physical.ProviderManifest, error) {
	schema, err := physical.Normalize(physical.PhysicalSchema{
		Version: physical.SchemaFormatVersion, CanonicalVersion: physical.CanonicalFormatVersion,
		Provider: provider, Namespace: namespace,
	})
	if err != nil {
		return physical.ProviderManifest{}, err
	}
	return schema.Provider, nil
}

func emitArtifacts(compiled compile.Result, request Request, compilation ir.CompilationIR, entries []bindings.Entry, providers []ProviderResult, migrationDocuments map[ir.Provider]reviewedMigrationDocument, modelFingerprint, contractFingerprint ir.Fingerprint, digest, generatorVersion, templateABI string, graphqlSchema *graphqlschema.Document, mcp bool) ([]manifest.Artifact, error) {
	stamp := &modelcodegen.FinalStamp{GenerationDigest: digest, GeneratorVersion: generatorVersion, TemplateABIVersion: templateABI}
	models, err := modelcodegen.Emit(modelcodegen.Request{Compilation: compilation, Packages: compiled.Packages, GolemImportPath: request.GolemImportPath, FinalStamp: stamp})
	if err != nil {
		return nil, fmt.Errorf("emit final model descriptors: %w", err)
	}
	eventFiles, err := eventcodegen.Emit(eventcodegen.Request{Compilation: compilation, Packages: compiled.Packages, GolemImportPath: request.GolemImportPath, FinalStamp: *stamp})
	if err != nil {
		return nil, fmt.Errorf("emit final event values: %w", err)
	}
	bound, err := bindings.Emit(bindings.Request{Compilation: compilation, Packages: compiled.Packages, Entries: entries, GolemImportPath: request.GolemImportPath, GenerationDigest: digest, GeneratorVersion: generatorVersion, TemplateABIVersion: templateABI})
	if err != nil {
		return nil, fmt.Errorf("emit final bindings: %w", err)
	}
	modelPackages := modelPackageSpecs(compilation, compiled.Packages)
	providerInputs := make([]registry.ProviderInput, len(providers))
	for index, provider := range providers {
		providerInputs[index] = registry.ProviderInput{Schema: provider.Schema, Fingerprint: provider.Fingerprint, SystemFingerprint: provider.SystemFingerprint, MigrationManifest: migrationDocuments[provider.Provider.Provider].manifest, MigrationModel: migrationDocuments[provider.Provider.Provider].modelSnapshot}
	}
	var mcpMutations []ir.CustomOperationContractIR
	for _, tool := range compiled.MCPCustom {
		if tool.Operation.Operation == ir.CustomOperationMutation {
			mcpMutations = append(mcpMutations, tool.Operation)
		}
	}
	application, err := registry.Emit(registry.Request{
		AppPackage: request.AppPackage, ModelPackages: modelPackages, Actor: compilation.Model.Schema.Actor,
		GolemImportPath: request.GolemImportPath, GenerationDigest: digest, GeneratorVersion: generatorVersion, TemplateABIVersion: templateABI, MCP: mcp, MCPMutations: mcpMutations,
		Schema: registry.SchemaInput{Model: compilation.Model, Contract: compilation.Contract, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint, Providers: providerInputs},
	})
	if err != nil {
		return nil, fmt.Errorf("emit application registry: %w", err)
	}
	artifacts := make([]manifest.Artifact, 0, len(models.Files)+len(eventFiles)+len(bound)+len(providers)+3)
	for _, file := range models.Files {
		artifact, err := goArtifact(compiled.ModuleDir, file.Path, manifest.ArtifactModelGo, file.Source)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	for _, file := range eventFiles {
		artifact, err := goArtifact(compiled.ModuleDir, file.Path, manifest.ArtifactEventGo, file.Source)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	for _, file := range bound {
		artifact, err := goArtifact(compiled.ModuleDir, file.Path, manifest.ArtifactBindingsGo, file.Source)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	artifact, err := goArtifact(compiled.ModuleDir, application.Path, manifest.ArtifactRegistryGo, application.Source)
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts, artifact)
	if graphqlSchema != nil {
		graphqlArtifacts, err := emitGraphQLArtifacts(compiled, request, compilation, *graphqlSchema, contractFingerprint, digest, generatorVersion, templateABI)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, graphqlArtifacts...)
	}
	modelBytes, _ := ir.CanonicalModel(compilation.Model)
	contractBytes, _ := ir.CanonicalContract(compilation.Contract)
	modelEnvelope, err := metadataEnvelope("model_snapshot", modelFingerprint, contractFingerprint, "", "", "", digest, generatorVersion, templateABI, modelBytes)
	if err != nil {
		return nil, err
	}
	contractEnvelope, err := metadataEnvelope("contract_metadata", modelFingerprint, contractFingerprint, "", "", "", digest, generatorVersion, templateABI, contractBytes)
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts,
		manifest.Artifact{Path: ".golem/generated/model.snapshot.json", Kind: manifest.ArtifactSnapshot, Content: modelEnvelope, GeneratedHeader: metadataHeader},
		manifest.Artifact{Path: ".golem/generated/contract.metadata.json", Kind: manifest.ArtifactMetadata, Content: contractEnvelope, GeneratedHeader: metadataHeader},
	)
	for _, provider := range providers {
		payload, err := json.Marshal(provider.Schema)
		if err != nil {
			return nil, fmt.Errorf("encode provider %s snapshot: %w", provider.Provider.Provider, err)
		}
		encoded, err := metadataEnvelope("physical_snapshot", modelFingerprint, contractFingerprint, provider.Provider.Provider, provider.Fingerprint, provider.SystemFingerprint, digest, generatorVersion, templateABI, payload)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, manifest.Artifact{Path: ".golem/generated/" + string(provider.Provider.Provider) + ".physical.snapshot.json", Kind: manifest.ArtifactProvider, Content: encoded, GeneratedHeader: metadataHeader})
	}
	return artifacts, nil
}

func emitGraphQLArtifacts(compiled compile.Result, request Request, compilation ir.CompilationIR, graphqlDocument graphqlschema.Document, contractFingerprint ir.Fingerprint, digest, generatorVersion, templateABI string) ([]manifest.Artifact, error) {
	graphqlAdapter, err := graphqlcodegen.Emit(graphqlcodegen.Request{
		PackageName: request.AppPackage.PackageName, AppImportPath: request.AppPackage.ImportPath,
		ModuleDir: compiled.ModuleDir, Env: request.Env,
		SDL: graphqlDocument.SDL, TypeOwners: graphqlDocument.TypeOwners, ContractFingerprint: contractFingerprint, Actor: compilation.Model.Schema.Actor,
		MutationModels: graphqlMutationModels(compilation), Compilation: &compilation, GolemImportPath: request.GolemImportPath,
		GenerationDigest: digest, GeneratorVersion: generatorVersion, TemplateABIVersion: templateABI,
		Executables: request.GraphQLExecutables,
	})
	if err != nil {
		return nil, fmt.Errorf("emit GraphQL Go adapter: %w", err)
	}
	artifacts := make([]manifest.Artifact, 0, 3+len(graphqlAdapter.Files))
	graphqlGoPath := filepath.Join(request.AppPackage.Directory, graphqlAdapter.Filename)
	graphqlGoArtifact, err := goArtifact(compiled.ModuleDir, graphqlGoPath, manifest.ArtifactGraphQLGo, graphqlAdapter.Source)
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts, graphqlGoArtifact)
	for _, file := range graphqlAdapter.Files {
		path := filepath.Join(request.AppPackage.Directory, graphqlcodegen.ExecutablePackageDirectory, file.Filename)
		artifact, err := goArtifact(compiled.ModuleDir, path, manifest.ArtifactGraphQLGo, file.Source)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	graphqlSDLPath, err := moduleRelative(compiled.ModuleDir, filepath.Join(request.AppPackage.Directory, graphqlcodegen.SDLFilename))
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts, manifest.Artifact{
		Path: graphqlSDLPath, Kind: manifest.ArtifactGraphQLSDL,
		Content: append([]byte(graphqlGeneratedHeader+"\n"), []byte(graphqlDocument.SDL)...), GeneratedHeader: graphqlGeneratedHeader,
	})
	clientSource, err := clientmanifest.Emit(compilation, contractFingerprint, graphqlDocument.SDL)
	if err != nil {
		return nil, fmt.Errorf("emit client manifest: %w", err)
	}
	clientPath, err := moduleRelative(compiled.ModuleDir, filepath.Join(request.AppPackage.Directory, clientmanifest.Filename))
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts, manifest.Artifact{Path: clientPath, Kind: manifest.ArtifactClientTS, Content: clientSource, GeneratedHeader: clientmanifest.Header})
	return artifacts, nil
}

func reviewedMigrationDocuments(reviewed []ReviewedMigration, providers []ProviderResult, model ir.ModelIR, modelFingerprint ir.Fingerprint) (map[ir.Provider]reviewedMigrationDocument, error) {
	result := make(map[ir.Provider]reviewedMigrationDocument, len(reviewed))
	declared := make(map[ir.Provider]ProviderResult, len(providers))
	for _, provider := range providers {
		declared[provider.Provider.Provider] = provider
	}
	for index, history := range reviewed {
		provider := history.Manifest.Provider.Provider
		physicalProvider, ok := declared[provider]
		if !ok || provider == "" {
			return nil, fmt.Errorf("reviewed migration history %d targets undeclared provider %q", index, provider)
		}
		if _, duplicate := result[provider]; duplicate {
			return nil, fmt.Errorf("reviewed migration history duplicates provider %s", provider)
		}
		if len(history.Manifest.Entries) == 0 {
			return nil, fmt.Errorf("reviewed migration history for provider %s is empty", provider)
		}
		head := history.Manifest.Entries[len(history.Manifest.Entries)-1]
		reviewedFingerprint := modelFingerprint
		var snapshot []byte
		if len(history.ModelSnapshot) != 0 {
			var err error
			reviewedFingerprint, err = ir.ReviewedModelFingerprint(model, history.ModelSnapshot)
			if err != nil {
				return nil, fmt.Errorf("reviewed migration model for provider %s: %w", provider, err)
			}
			if reviewedFingerprint != modelFingerprint {
				snapshot = append([]byte(nil), history.ModelSnapshot...)
			}
		}
		if head.AfterModel != migration.Digest(reviewedFingerprint) || head.AfterPhysical != migration.Digest(physicalProvider.Fingerprint) {
			return nil, fmt.Errorf("reviewed migration history for provider %s does not match the generated model and physical schema", provider)
		}
		encoded, err := migration.EncodeManifest(history.Manifest, history.Files)
		if err != nil {
			return nil, fmt.Errorf("encode reviewed migration history for provider %s: %w", provider, err)
		}
		result[provider] = reviewedMigrationDocument{manifest: encoded, modelSnapshot: snapshot}
	}
	if len(reviewed) != 0 && len(result) != len(declared) {
		return nil, fmt.Errorf("reviewed migration history must contain exactly one non-empty manifest for every declared provider")
	}
	return result, nil
}

const metadataHeader = `{"_golemGenerated":"golem:p1:artifact:v1",`
const graphqlGeneratedHeader = `# Code generated by golem. DO NOT EDIT.`

type generatedEnvelope struct {
	Kind                string          `json:"kind"`
	FormatVersion       uint16          `json:"formatVersion"`
	ModelFingerprint    ir.Fingerprint  `json:"modelFingerprint"`
	ContractFingerprint ir.Fingerprint  `json:"contractFingerprint"`
	Provider            ir.Provider     `json:"provider,omitempty"`
	PhysicalFingerprint ir.Fingerprint  `json:"physicalFingerprint,omitempty"`
	SystemFingerprint   ir.Fingerprint  `json:"systemFingerprint,omitempty"`
	GenerationDigest    string          `json:"generationDigest"`
	GeneratorVersion    string          `json:"generatorVersion"`
	TemplateABIVersion  string          `json:"templateAbiVersion"`
	Payload             json.RawMessage `json:"payload"`
}

func metadataEnvelope(kind string, modelFingerprint, contractFingerprint ir.Fingerprint, provider ir.Provider, physicalFingerprint, systemFingerprint ir.Fingerprint, digest, generatorVersion, templateABI string, payload []byte) ([]byte, error) {
	value := generatedEnvelope{Kind: kind, FormatVersion: 1, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint, Provider: provider, PhysicalFingerprint: physicalFingerprint, SystemFingerprint: systemFingerprint, GenerationDigest: digest, GeneratorVersion: generatorVersion, TemplateABIVersion: templateABI, Payload: append(json.RawMessage(nil), payload...)}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode generated %s envelope: %w", kind, err)
	}
	if len(encoded) < 2 || string(encoded[:2]) != "{\n" {
		return nil, fmt.Errorf("encode generated %s envelope: noncanonical object", kind)
	}
	result := append([]byte(metadataHeader+"\n"), encoded[2:]...)
	result = append(result, '\n')
	return result, nil
}

func modelPackageSpecs(compilation ir.CompilationIR, specs []modelcodegen.PackageSpec) []modelcodegen.PackageSpec {
	wanted := map[string]bool{}
	for _, model := range compilation.Model.Models {
		wanted[model.Go.PackagePath] = true
	}
	var result []modelcodegen.PackageSpec
	for _, spec := range specs {
		if wanted[spec.ImportPath] {
			result = append(result, spec)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ImportPath < result[j].ImportPath })
	return result
}

func graphqlMutationModels(compilation ir.CompilationIR) []graphqlcodegen.MutationModel {
	mutable := map[ir.ModelID]bool{}
	for _, contract := range compilation.Contract.Models {
		if !contract.Exposed {
			continue
		}
		for _, operation := range contract.Operations {
			switch operation {
			case ir.OperationCreate, ir.OperationUpdate, ir.OperationUpsert, ir.OperationDelete, ir.OperationUpdateMany, ir.OperationDeleteMany:
				mutable[contract.ModelID] = true
			}
		}
	}
	var result []graphqlcodegen.MutationModel
	for _, model := range compilation.Model.Models {
		if mutable[model.ID] {
			result = append(result, graphqlcodegen.MutationModel{PackagePath: model.Go.PackagePath, GoName: model.Go.Name})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].PackagePath != result[j].PackagePath {
			return result[i].PackagePath < result[j].PackagePath
		}
		return result[i].GoName < result[j].GoName
	})
	return result
}

func goArtifact(moduleDir, filePath string, kind manifest.ArtifactKind, content []byte) (manifest.Artifact, error) {
	relative, err := moduleRelative(moduleDir, filePath)
	if err != nil {
		return manifest.Artifact{}, err
	}
	return manifest.Artifact{Path: relative, Kind: kind, Content: append([]byte(nil), content...), GeneratedHeader: manifest.GeneratedHeader}, nil
}

func moduleRelative(moduleDir, value string) (string, error) {
	if !filepath.IsAbs(value) {
		value = filepath.Join(moduleDir, value)
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(moduleDir)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, absolute)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("generated artifact %q is outside module root", value)
	}
	return filepath.ToSlash(relative), nil
}

func buildManifest(modelFingerprint, contractFingerprint ir.Fingerprint, providers []ProviderResult, migrationDocuments map[ir.Provider]reviewedMigrationDocument, artifacts []manifest.Artifact, generatorVersion, templateABI string) (manifest.Result, error) {
	fingerprints := make([]manifest.ProviderFingerprint, len(providers))
	for index, provider := range providers {
		fingerprints[index] = manifest.ProviderFingerprint{Provider: provider.Provider.Provider, Fingerprint: provider.Fingerprint, SystemFingerprint: provider.SystemFingerprint}
		if document := migrationDocuments[provider.Provider.Provider].manifest; len(document) != 0 {
			digest := sha256.Sum256(document)
			fingerprints[index].MigrationFingerprint = ir.Fingerprint(hex.EncodeToString(digest[:]))
		}
	}
	return manifest.Build(manifest.Request{ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint, ProviderFingerprints: fingerprints, GeneratorVersion: generatorVersion, TemplateABIVersion: templateABI, Artifacts: artifacts})
}

// compileProspective type-checks the prospective generated packages together
// with the consumer packages they import, under an alternate module
// configuration in one scratch directory outside the module. It fails when
// the graph does not compile, and when the scratch directory cannot be
// removed.
func compileProspective(ctx context.Context, compiled compile.Result, request Request, artifacts []manifest.Artifact) (err error) {
	overlay := map[string][]byte{}
	retained := map[string]bool{}
	packageByDir := map[string]string{}
	patterns := map[string]bool{request.AppPackage.ImportPath: true, compiled.Compilation.Model.Schema.Actor.PackagePath: true}
	for _, spec := range append(append([]modelcodegen.PackageSpec(nil), compiled.Packages...), request.AppPackage) {
		directory, _ := filepath.Abs(spec.Directory)
		packageByDir[filepath.Clean(directory)] = spec.PackageName
	}
	for _, model := range compiled.Compilation.Model.Models {
		patterns[model.Go.PackagePath] = true
	}
	for _, artifact := range artifacts {
		if !isGoArtifact(artifact.Kind) {
			continue
		}
		absolute := filepath.Join(compiled.ModuleDir, filepath.FromSlash(artifact.Path))
		overlay[filepath.Clean(absolute)] = append([]byte(nil), artifact.Content...)
		retained[artifact.Path] = true
	}
	if request.PreviousManifest != nil {
		for _, entry := range request.PreviousManifest.Artifacts {
			if retained[entry.Path] || !isGoArtifact(entry.Kind) {
				continue
			}
			absolute := filepath.Join(compiled.ModuleDir, filepath.FromSlash(entry.Path))
			canonical, canonicalErr := moduleRelative(compiled.ModuleDir, absolute)
			if canonicalErr != nil || canonical != entry.Path {
				return fmt.Errorf("refusing noncanonical stale generated path %q", entry.Path)
			}
			content, err := os.ReadFile(absolute)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("inspect stale generated file %s: %w", entry.Path, err)
			}
			if entry.GeneratedHeader == "" || firstLine(content) != entry.GeneratedHeader {
				return fmt.Errorf("refusing to exclude stale generated file %q without its exact ownership header", entry.Path)
			}
			packageName := packageByDir[filepath.Clean(filepath.Dir(absolute))]
			if packageName == "" {
				parsed, parseErr := parser.ParseFile(token.NewFileSet(), absolute, content, parser.PackageClauseOnly)
				if parseErr != nil {
					return fmt.Errorf("cannot identify package for stale generated file %q: %w", entry.Path, parseErr)
				}
				if parsed.Name == nil || !token.IsIdentifier(parsed.Name.Name) {
					return fmt.Errorf("cannot identify package for stale generated file %q", entry.Path)
				}
				packageName = parsed.Name.Name
			}
			overlay[filepath.Clean(absolute)] = []byte("package " + packageName + "\n")
		}
	}
	orderedPatterns := make([]string, 0, len(patterns))
	for pattern := range patterns {
		orderedPatterns = append(orderedPatterns, pattern)
	}
	sort.Strings(orderedPatterns)
	directory, err := scratch.New(compiled.ModuleDir, "golem-prospective-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, directory.Remove()) }()
	overrides, err := gomodfile.OwnedWorkspace(ctx, compiled.ModuleDir, request.Env, directory.Path())
	if err != nil {
		return err
	}
	buildFlags, err := gomodfile.BuildFlags(ctx, compiled.ModuleDir, overrides, directory.Path())
	if err != nil {
		return err
	}
	environment, err := gotoolchain.PinnedEnvironment(overrides)
	if err != nil {
		return err
	}
	mode := packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports | packages.NeedDeps | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedTypesSizes | packages.NeedModule
	loaded, err := packages.Load(&packages.Config{Context: ctx, Dir: compiled.ModuleDir, Env: environment, Mode: mode, Overlay: overlay, BuildFlags: buildFlags}, orderedPatterns...)
	if err != nil {
		return fmt.Errorf("prospective package load: %w", err)
	}
	loadedByPath := map[string]bool{}
	seenPackages := map[*packages.Package]bool{}
	var allPackages []*packages.Package
	var visit func(*packages.Package)
	visit = func(pkg *packages.Package) {
		if pkg == nil || seenPackages[pkg] {
			return
		}
		seenPackages[pkg] = true
		loadedByPath[pkg.PkgPath] = true
		allPackages = append(allPackages, pkg)
		paths := make([]string, 0, len(pkg.Imports))
		for importPath := range pkg.Imports {
			paths = append(paths, importPath)
		}
		sort.Strings(paths)
		for _, importPath := range paths {
			visit(pkg.Imports[importPath])
		}
	}
	for _, pkg := range loaded {
		visit(pkg)
	}
	var messages []string
	for _, pattern := range orderedPatterns {
		if !loadedByPath[pattern] {
			messages = append(messages, "requested root "+pattern+" was not loaded")
		}
	}
	for _, pkg := range allPackages {
		for _, packageError := range pkg.Errors {
			if strings.HasPrefix(packageError.Msg, "# ") && strings.Contains(packageError.Msg, "\n") {
				continue
			}
			messages = append(messages, pkg.PkgPath+": "+packageError.Msg)
		}
	}
	sort.Strings(messages)
	if len(messages) != 0 {
		return fmt.Errorf("prospective generated graph does not compile: %s", strings.Join(messages, "; "))
	}
	return nil
}

func isGoArtifact(kind manifest.ArtifactKind) bool {
	return kind == manifest.ArtifactModelGo || kind == manifest.ArtifactEventGo || kind == manifest.ArtifactBindingsGo || kind == manifest.ArtifactRegistryGo || kind == manifest.ArtifactGraphQLGo || kind == manifest.ArtifactMCPGo
}

func firstLine(content []byte) string {
	line := string(content)
	if index := strings.IndexByte(line, '\n'); index >= 0 {
		line = line[:index]
	}
	return strings.TrimSuffix(line, "\r")
}
