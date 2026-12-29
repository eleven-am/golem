// Package pipeline composes the complete P1 generation graph in memory. It
// deliberately stops before publication, CLI behavior, or migration history.
package pipeline

import (
	"context"
	"fmt"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/bindings"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/resolve"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
)

type ProviderOptions struct {
	Provider ir.Provider
	Options  physical.LowerOptions
}

type Request struct {
	Compile            compile.Config
	AppPackage         modelcodegen.PackageSpec
	Lowerers           []physical.Lowerer
	LowerOptions       []ProviderOptions
	PreviousManifest   *manifest.Manifest
	GolemImportPath    string
	GeneratorVersion   string
	TemplateABIVersion string
	Env                []string
	// ReviewedMigrations are verified immutable histories embedded into the
	// generated application. Production CLI generation supplies exactly one
	// non-empty history for every declared provider.
	ReviewedMigrations []ReviewedMigration
	// GraphQLExecutables shares pinned gqlgen runs across every Build that
	// receives the same cache. Build supplies its own cache when it is nil.
	GraphQLExecutables *graphqlcodegen.ExecutableCache
}

type ReviewedMigration struct {
	Manifest      migration.Manifest
	Files         map[string][]byte
	ModelSnapshot []byte
}

type reviewedMigrationDocument struct {
	manifest      []byte
	modelSnapshot []byte
}

type ProviderResult struct {
	Provider          physical.ProviderManifest
	Schema            physical.PhysicalSchema
	Fingerprint       ir.Fingerprint
	SystemFingerprint ir.Fingerprint
}

type Result struct {
	Prospective         manifest.Result
	Compilation         ir.CompilationIR
	ModelFingerprint    ir.Fingerprint
	ContractFingerprint ir.Fingerprint
	ModulePath          string `json:"-"`
	ModuleDir           string `json:"-"`
	Bindings            []bindings.Entry
	Providers           []ProviderResult
	// GraphQLSchema is the GraphQL document this generation publishes, nil
	// when the schema declares WithoutGraphQL.
	GraphQLSchema *graphqlschema.Document `json:"-"`
	// NestedWriteSources records which declaration decided each relation
	// field's nested write level.
	NestedWriteSources map[ir.FieldID]resolve.LevelSource `json:"-"`
}

// DiagnosticsError is a failed Build or Analyze: its compiler diagnostics,
// and Cause, the failure they explain when that failure carries no
// diagnostics of its own, or nil.
type DiagnosticsError struct {
	Diagnostics []ir.Diagnostic
	Cause       error
}

// Error joins every diagnostic as "code: message", followed by Cause.
func (e *DiagnosticsError) Error() string {
	parts := make([]string, 0, len(e.Diagnostics)+1)
	for _, diagnostic := range e.Diagnostics {
		parts = append(parts, fmt.Sprintf("%s: %s", diagnostic.Code, diagnostic.Message))
	}
	if e.Cause != nil {
		parts = append(parts, e.Cause.Error())
	}
	return strings.Join(parts, "; ")
}

// Unwrap returns Cause.
func (e *DiagnosticsError) Unwrap() error {
	return e.Cause
}

func Build(ctx context.Context, request Request) (Result, error) {
	result, err := build(ctx, request)
	return result, explainGoFailure(ctx, err)
}

// Analyze runs every Build stage that reviewed migration history cannot
// change: source compilation, binding discovery, contract canonicalization,
// and provider lowering. Build is Analyze followed by Analysis.Build.
func Analyze(ctx context.Context, request Request) (*Analysis, error) {
	analysis, err := analyze(ctx, request)
	return analysis, explainGoFailure(ctx, err)
}

// Build emits, stamps, and prospectively compiles the analysed graph with the
// given reviewed migration history in place of Request.ReviewedMigrations.
func (analysis *Analysis) Build(ctx context.Context, reviewed []ReviewedMigration) (Result, error) {
	result, err := analysis.build(ctx, reviewed)
	return result, explainGoFailure(ctx, err)
}

func (analysis *Analysis) ModelFingerprint() ir.Fingerprint {
	return analysis.modelFingerprint
}

func (analysis *Analysis) MigrationModelFingerprint() (ir.Fingerprint, error) {
	return ir.MigrationModelFingerprint(analysis.compilation.Model)
}

func (analysis *Analysis) Providers() []ProviderResult {
	return append([]ProviderResult(nil), analysis.providers...)
}

// CheckDocumentation validates the source descriptions of the generated schema.
func (analysis *Analysis) CheckDocumentation() error {
	if len(analysis.documentationDiagnostics) != 0 {
		return diagnosticsError(analysis.documentationDiagnostics)
	}
	return nil
}

// PreviewDocumentation returns the public SDL and the source description gaps.
func (analysis *Analysis) PreviewDocumentation() (string, []ir.Diagnostic) {
	if analysis.graphqlSchema == nil {
		return "", []ir.Diagnostic{}
	}
	return analysis.graphqlSchema.SDL, append([]ir.Diagnostic{}, analysis.documentationDiagnostics...)
}
