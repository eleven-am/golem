// Package methods type-checks and statically interprets GolemModel and
// GraphQL extension declarations.
//
// The interpreter consumes generated descriptor overlays; it never executes
// application code and never recovers meaning by reparsing source text.
package methods

import (
	"context"

	analyticscontract "github.com/eleven-am/golem/go/internal/analytics/contract"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/compiler/schemaexpr"
	graphqlcontract "github.com/eleven-am/golem/go/internal/graphql/contract"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	"github.com/eleven-am/golem/go/internal/policy/scopecontract"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	compilerconcurrency "github.com/eleven-am/golem/go/internal/tooling/compiler/concurrency"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/keyindex"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
)

// Config contains the resolved model graph and the package locations needed
// to type-check the registered model packages on a clean checkout.
type Config struct {
	extensionReceivers map[ir.GoNamedTypeIR]bool
	Dir                string
	ModulePath         string
	Env                []string
	Compilation        ir.CompilationIR
	Packages           []modelcodegen.PackageSpec
	Bootstrap          modelcodegen.Result
	Registry           *schemaexpr.Registry
	IDRegistry         *ir.IDRegistry
	GolemImportPath    string
	// TolerateTypeErrors continues past P1_METHOD_TYPECHECK diagnostics so a
	// caller can recover the declared model surface while the supplied
	// bootstrap is still incomplete. The diagnostics are still returned, and
	// GraphQL declarations, which never shape the generated surface, are not
	// interpreted.
	TolerateTypeErrors bool
	BuildFlags         []string
}

// RelationOptionDeclaration is kept separate from keyindex input because
// relation linking owns foreign-key construction.
type RelationOptionDeclaration struct {
	ModelID       ir.ModelID
	RelationID    ir.RelationID
	RelationField ir.FieldID
	OnUpdate      *ir.ReferentialAction
	OnDelete      *ir.ReferentialAction
	Provider      ir.ProviderScope
	Span          ir.SourceSpan
}

// ModelMCPExposure records an MCP selection before model and GraphQL input
// capabilities have been resolved.
type ModelMCPExposure struct {
	ModelID           ir.ModelID
	Operations        []ir.Operation
	Explicit          bool
	InheritedDefaults bool
	DefaultSelection  []projection.ModelSelection
	Input             *MCPInputSelection
	SelectionSpan     ir.SourceSpan
	Configurations    []MCPOperationConfiguration
	Span              ir.SourceSpan
}

// MCPInputSelection is an authored allowlist and its declaration location.
// A nonnil selection with no fields explicitly offers no data fields.
type MCPInputSelection struct {
	Fields []ir.FieldID
	Span   ir.SourceSpan
}

// MCPOperationConfiguration holds optional selection and result bounds for
// one enabled operation. It is not part of the public GraphQL contract.
type MCPOperationConfiguration struct {
	Metadata  *catalog.ToolMetadata
	Operation ir.Operation
	Selection []projection.ModelSelection
	Input     *MCPInputSelection
	MaxItems  uint32
	Span      ir.SourceSpan
}

type Result struct {
	Descriptions          []ir.Description
	ExtensionReceivers    []ir.GoNamedTypeIR
	Advanced              []keyindex.AdvancedModelDeclarations
	RelationOptions       []RelationOptionDeclaration
	OptimisticConcurrency []compilerconcurrency.Declaration
	GraphQLModels         []graphqlcontract.ModelPatch
	MCPModels             []ModelMCPExposure
	MCPCustom             []MCPCustomOperation
	MCPTypes              []ir.GraphQLTypeDefinitionIR
	MCPTypeDescriptions   []ir.Description
	MCPDocuments          []MCPDocumentDeclaration
	GraphQLComputed       []graphqlextension.ComputedDeclaration
	GraphQLCustom         []graphqlextension.CustomOperationDeclaration
	GraphQLTypes          []ir.GraphQLTypeDefinitionIR
	TxOperations          []TxOperationDeclaration
	AnalyticsModels       []analyticscontract.ModelPatch
	Extensions            []ir.ProviderExtensionIR
	ScopeTemplates        []scopecontract.Declaration
	FactTemplates         []scopecontract.FactDeclaration
	Diagnostics           []ir.Diagnostic
}

// Interpret loads every registered model and schema package with the fresh
// generated overlay, type-checks it, and interprets each exact GolemModel,
// model DefineGraphQL, and schema DefineGraphQL declaration.
func Interpret(ctx context.Context, config Config) Result {
	return interpret(ctx, config)
}
