package main

import (
	"context"
	"errors"
	"flag"
	"io"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/operator"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/bindings"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
	"github.com/eleven-am/golem/go/internal/tooling/generate/publication"
	"github.com/eleven-am/golem/go/internal/tooling/migration/workflow"
)

type inspectProvider struct {
	Provider          physical.ProviderManifest `json:"provider"`
	Fingerprint       ir.Fingerprint            `json:"fingerprint"`
	SystemFingerprint ir.Fingerprint            `json:"systemFingerprint"`
	Schema            physical.PhysicalSchema   `json:"schema"`
}

type inspectOutput struct {
	FormatVersion       uint16            `json:"formatVersion"`
	Model               ir.ModelIR        `json:"model"`
	Contract            ir.ContractIR     `json:"contract"`
	Providers           []inspectProvider `json:"providers"`
	ModelFingerprint    ir.Fingerprint    `json:"modelFingerprint"`
	ContractFingerprint ir.Fingerprint    `json:"contractFingerprint"`
	GenerationDigest    string            `json:"generationDigest"`
	Policies            []inspectPolicy   `json:"policies"`
	PolicyOperators     []inspectOperator `json:"policyOperators"`
	Diagnostics         []ir.Diagnostic   `json:"diagnostics,omitempty"`
}

type inspectDocumentationOutput struct {
	FormatVersion uint16          `json:"formatVersion"`
	SDL           string          `json:"sdl"`
	Diagnostics   []ir.Diagnostic `json:"diagnostics"`
}

type inspectPolicy struct {
	ModelID     ir.ModelID `json:"modelId"`
	PackagePath string     `json:"packagePath"`
	Receiver    string     `json:"receiver"`
	Method      string     `json:"method"`
}

type inspectOperator struct {
	ID                 uint16   `json:"id"`
	Name               string   `json:"name"`
	DeclaredProviders  []string `json:"declaredProviders"`
	AgreementProviders []string `json:"agreementProviders"`
	Capability         uint16   `json:"capability,omitempty"`
	TwoValued          bool     `json:"twoValued"`
}

func runInspect(ctx context.Context, directory string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("inspect", flag.ContinueOnError)
	flags.SetOutput(stderr)
	options := commonOptions{}
	flags.StringVar(&options.schemaPattern, "schema", ".", "Go package pattern containing the schema root")
	flags.StringVar(&options.root, "root", "DefineSchema", "schema root function name")
	flags.StringVar(&options.manifestPath, "manifest", manifest.DefaultPath, "module-relative generated manifest path")
	docs := flags.Bool("docs", false, "preview public GraphQL descriptions and report gaps")
	mcp := flags.Bool("mcp", false, "show the normalized MCP tool catalog")
	mcpTool := flags.String("mcp-tool", "", "show one MCP tool by its exact registered name")
	if err := flags.Parse(args); err != nil || options.schemaPattern == "" || flags.NArg() != 0 {
		writeError(stderr, errors.New(usage))
		return 2
	}
	toolRequested := false
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "mcp-tool" {
			toolRequested = true
		}
	})
	if toolRequested && *mcpTool == "" {
		writeError(stderr, errors.New("--mcp-tool requires a registered tool name"))
		return 2
	}
	if (*docs && (*mcp || toolRequested)) || (*mcp && toolRequested) {
		writeError(stderr, errors.New("--docs, --mcp, and --mcp-tool are mutually exclusive"))
		return 2
	}
	module, err := resolveModule(directory)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	settled, err := publication.RequireSettled(ctx, module.directory)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	defer settled.Release()
	previous, err := readPreviousManifest(module.directory, options.manifestPath)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	request := pipelineRequest(directory, options, modelcodegen.PackageSpec{}, previous)
	head, err := optionalMigrationHead(module.directory, workflow.DefaultRoot, false)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	request.Compile.PreviousModel = head
	if *docs || *mcp || toolRequested {
		analysis, err := pipeline.Analyze(ctx, request)
		if err != nil {
			return writeBuildFailure(stdout, stderr, module.directory, err)
		}
		if *mcp || toolRequested {
			catalog, err := analysis.MCPInspection()
			if err != nil {
				return writeBuildFailure(stdout, stderr, module.directory, err)
			}
			if err := writeMCPInspection(stdout, catalog, *mcpTool); err != nil {
				writeError(stderr, err)
				return 1
			}
			return 0
		}
		sdl, diagnostics := analysis.PreviewDocumentation()
		if err := encodeJSON(stdout, inspectDocumentationOutput{FormatVersion: 1, SDL: sdl, Diagnostics: diagnostics}); err != nil {
			writeError(stderr, err)
			return 1
		}
		return 0
	}
	result, err := pipeline.Build(ctx, request)
	if err != nil {
		return writeBuildFailure(stdout, stderr, module.directory, err)
	}
	providers := make([]inspectProvider, len(result.Providers))
	for index, provider := range result.Providers {
		providers[index] = inspectProvider{Provider: provider.Provider, Fingerprint: provider.Fingerprint, SystemFingerprint: provider.SystemFingerprint, Schema: provider.Schema}
	}
	policies := make([]inspectPolicy, 0)
	for _, entry := range result.Bindings {
		if entry.Kind == bindings.BindingPolicy {
			policies = append(policies, inspectPolicy{ModelID: entry.ModelID, PackagePath: entry.PackagePath, Receiver: entry.Receiver, Method: entry.Method})
		}
	}
	operators := make([]inspectOperator, 0, len(operator.Entries()))
	for _, entry := range operator.Entries() {
		operators = append(operators, inspectOperator{ID: uint16(entry.ID()), Name: entry.Name(), DeclaredProviders: inspectPolicyProviders(entry.DeclaredProviders()), AgreementProviders: inspectPolicyProviders(entry.AgreementProviders()), Capability: uint16(entry.Capability()), TwoValued: entry.SQLIsTwoValued()})
	}
	output := inspectOutput{
		FormatVersion: 2, Model: result.Compilation.Model, Contract: result.Compilation.Contract,
		Providers:        providers,
		ModelFingerprint: result.ModelFingerprint, ContractFingerprint: result.ContractFingerprint,
		GenerationDigest: result.Prospective.GenerationDigest,
		Policies:         policies, PolicyOperators: operators,
		Diagnostics: uncoveredListOrderings(result.Compilation),
	}
	if err := encodeJSON(stdout, output); err != nil {
		writeError(stderr, err)
		return 1
	}
	return 0
}

func inspectPolicyProviders(providers policyir.ProviderSet) []string {
	result := make([]string, 0, 2)
	if providers.Valid() {
		for _, provider := range providers.Providers() {
			switch provider {
			case policyir.ProviderSQLite:
				result = append(result, "sqlite")
			case policyir.ProviderPostgreSQL:
				result = append(result, "postgresql")
			}
		}
	}
	return result
}
