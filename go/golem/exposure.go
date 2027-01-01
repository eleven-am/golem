package golem

// TransportOption is a model exposure option. It is implemented by GraphQL
// options, ExposeGraphQL(), and MCP(...).
type TransportOption interface{ transportOption() }

// Expose selects the transports for M. Without it, the existing GraphQL
// defaults apply. GraphQLOperations or ExposeGraphQL opts the model into
// GraphQL. An MCP-only declaration keeps the model out of the public schema.
func Expose[M any](_ ...TransportOption) ModelOption[M] { return modelOption[M]{} }

type exposeGraphQLOption struct{}

func (exposeGraphQLOption) transportOption() {}
func (exposeGraphQLOption) customOption()    {}

// ExposeGraphQL opts into the default GraphQL model operations. Use
// GraphQLOperations instead to declare the exact model operation list. Pass
// ExposeGraphQL to Query or Mutation in DefineOperations to expose that root.
// The compiler marker implements TransportOption and CustomOption.
func ExposeGraphQL() exposeGraphQLOption { return exposeGraphQLOption{} }

type mcpExposure struct{}

func (mcpExposure) transportOption() {}
func (mcpExposure) customOption()    {}

// MCPOption is an option nested inside MCP.
type MCPOption interface{ mcpOption() }

type mcpOption struct{}

func (mcpOption) mcpOption() {}

// MCP selects MCP exposure for a model. Its operation list defaults to the
// supported operations selected by GraphQLOperations, or to get, list, create
// and update when ExposeGraphQL selects the GraphQL defaults. On Query and
// Mutation in DefineOperations, MCP accepts an optional name and description.
// A custom query may also select MCPFlatResponse and MCPEmbeddedResource.
// The compiler marker implements TransportOption and CustomOption.
func MCP(_ ...any) mcpExposure { return mcpExposure{} }

// MCPOperation identifies a generated model operation eligible for MCP.
// GroupBy and RelationGroupBy correspond to their GraphQL analytics operations.
type MCPOperation string

const (
	MCPFindOne         MCPOperation = "findOne"
	MCPFindMany        MCPOperation = "findMany"
	MCPCreate          MCPOperation = "create"
	MCPUpdate          MCPOperation = "update"
	MCPUpsert          MCPOperation = "upsert"
	MCPDelete          MCPOperation = "delete"
	MCPUpdateMany      MCPOperation = "updateMany"
	MCPDeleteMany      MCPOperation = "deleteMany"
	MCPAggregate       MCPOperation = "aggregate"
	MCPGroupBy         MCPOperation = "groupBy"
	MCPRelationGroupBy MCPOperation = "relationGroupBy"
)

// MCPOperations sets the exact operation list, replacing GraphQL inheritance.
func MCPOperations(_ ...MCPOperation) MCPOption { return mcpOption{} }

type mcpSelectionOption struct{}

func (mcpSelectionOption) mcpOption()    {}
func (mcpSelectionOption) customOption() {}

// MCPSelect sets the model's default output fields inside MCP or replaces
// them for one operation inside MCPConfigure. On an MCP custom operation,
// it selects the fields of a model in the result. Nest it in MCPResultField
// to select a model at one result path. Related rows require an explicit
// selection on the generated relation handle.
// The compiler marker implements MCPOption and CustomOption.
func MCPSelect[M any](_ ...Selection[M]) mcpSelectionOption { return mcpSelectionOption{} }

type mcpResultSelection interface{ mcpResultSelection() }

func (mcpSelectionOption) mcpResultSelection() {}

type mcpResultFieldOption struct{}

func (mcpResultFieldOption) customOption()       {}
func (mcpResultFieldOption) mcpResultSelection() {}

// MCPResultField includes a field in a custom MCP operation's output. Supply
// a direct field accessor, such as func(out Result) string { return out.Name }.
// At each output object, these options limit the selected fields to those named.
// Use nested MCPResultField options for an object and MCPSelect for a model row
// or a list of model rows. An object without field options keeps its default shape.
func MCPResultField[R, F any](_ func(R) F, _ ...mcpResultSelection) mcpResultFieldOption {
	return mcpResultFieldOption{}
}

// MCPInput limits the scalar data fields offered by generated write tools.
// A model-level list is the upper bound for any operation-specific list.
func MCPInput[M any](_ ...Column[M]) MCPOption { return mcpOption{} }

// MCPConfigure narrows an operation already selected for MCP. Its options
// include MCPMetadata, MCPSelect, MCPInput, and MaxItems. Golem checks these declarations statically.
func MCPConfigure(_ MCPOperation, _ ...any) MCPOption { return mcpOption{} }
