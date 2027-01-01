package compile

import (
	"bytes"
	"context"
	"fmt"

	analyticscontract "github.com/eleven-am/golem/go/internal/analytics/contract"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/compiler/schemaexpr"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	"github.com/eleven-am/golem/go/internal/policy/scopecontract"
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
)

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
	if len(interpreted.MCPModels) != 0 && !hasErrors(diagnostics) && !raw.Root.WithoutGraphQL {
		mcpModels := make(map[ir.ModelID]bool, len(interpreted.MCPModels))
		for _, model := range interpreted.MCPModels {
			mcpModels[model.ModelID] = true
		}
		diagnostics = append(diagnostics, resolve.ValidateMCPOnlyRelations(raw, resolved.Compilation, mcpModels)...)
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
	var mcpModels []ModelMCPExposure
	if len(interpreted.MCPModels) != 0 && !hasErrors(diagnostics) {
		var mcpDiagnostics []ir.Diagnostic
		mcpModels, mcpDiagnostics = normalizeMCPModelExposure(resolved.Compilation, interpreted.MCPModels, !raw.Root.WithoutGraphQL)
		diagnostics = append(diagnostics, mcpDiagnostics...)
	}
	if !hasErrors(diagnostics) {
		diagnostics = append(diagnostics, validateMCPCustomSelections(resolved.Compilation, interpreted.MCPCustom, interpreted.MCPTypes)...)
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
	result := finishWithMetadata(raw, resolved.Compilation, diagnostics, nestedWriteSources, specs, modulePath, moduleDir)
	if result.Compilation != nil {
		result.Descriptions = interpreted.Descriptions
		result.MCPModels = mcpModels
		result.MCPCustom = interpreted.MCPCustom
		result.MCPTypes = interpreted.MCPTypes
		result.MCPTypeDescriptions = interpreted.MCPTypeDescriptions
		result.GraphQL = result.GraphQL && (len(mcpModels)+len(interpreted.MCPCustom) == 0 || hasPublicGraphQL(result.Compilation.Contract))
		result.MCPDocuments = interpreted.MCPDocuments
	}
	return result, nil
}

func methodBootstrap(raw ir.RawDeclIR, compilation ir.CompilationIR, specs []modelcodegen.PackageSpec, surfaceFrom *ir.CompilationIR) (modelcodegen.Result, []ir.Diagnostic) {
	appPackage, appFound := packageSpec(specs, compilation.Model.Schema.PackagePath)
	if surfaceFrom != nil {
		if !appFound {
			return modelcodegen.Result{}, []ir.Diagnostic{ir.NewError("P1_METHOD_REGISTRY_SHELL_PACKAGE", fmt.Sprintf("schema-root application package %q is unavailable", compilation.Model.Schema.PackagePath), raw.Root.Span)}
		}
		bootstrap, err := surface.Emit(surface.Request{Compilation: *surfaceFrom, Packages: specs, AppPackage: appPackage, WithoutGraphQL: raw.Root.WithoutGraphQL, MCP: true})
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
		return surface.Emit(surface.Request{Compilation: compilation, Packages: specs, AppPackage: appPackage, WithoutGraphQL: withoutGraphQL, MCP: true})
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
