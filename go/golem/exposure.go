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

// ExposeGraphQL opts into the default GraphQL model operations. Use
// GraphQLOperations instead to declare the exact operation list.
func ExposeGraphQL() exposeGraphQLOption { return exposeGraphQLOption{} }

type mcpExposure struct{}

func (mcpExposure) transportOption() {}

// MCPOption is an option nested inside MCP.
type MCPOption interface{ mcpOption() }

type mcpOption struct{}

func (mcpOption) mcpOption() {}

// MCP selects MCP exposure for a model. Its operation list defaults to the
// supported operations selected by GraphQLOperations, or to get, list, create
// and update when ExposeGraphQL selects the GraphQL defaults.
func MCP(_ ...any) mcpExposure { return mcpExposure{} }

// MCPOperation identifies a generated model operation eligible for MCP.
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
