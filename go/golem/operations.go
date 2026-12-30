package golem

// Operations is the parameter of a schema package's DefineOperations function,
// which declares transaction operations with TxOperation and custom operations
// with Query or Mutation. golem generate reads these declarations statically.
// The value has no run-time behavior.
type Operations struct{ _ operationsMarker }
type operationsMarker struct{}

// TxOperation declares the transaction operation name, implemented by
// operation, inside DefineOperations. operation must be a package-level
// function of the schema package with the signature func(context.Context,
// *CallerTx[P], Args) (R, error), and name must be a Go identifier unique in
// the schema; mistakes fail golem generate with a P11_OPERATION diagnostic.
// golem generate reads the call statically; calling it at run time has no
// effect.
func TxOperation[Operation any](_ *Operations, _ string, _ Operation) {}

// MCPDocument declares a named operation in a checked-in, module-relative
// GraphQL file as an MCP tool. Use it inside DefineOperations. Pass the file
// path, GraphQL operation name, and MCPMetadata after the operations destination.
// Pass MCPFlatResponse to publish the selected object without its root field.
// Pass MCPReadComplexity to set a reviewed budget for this fixed query.
func MCPDocument(_ *Operations, path, operationName string, _ mcpMetadataOption, _ ...mcpDocumentOption) {
}

type mcpDocumentOption struct{}

// MCPFlatResponse publishes the single non-null object root of a fixed read
// document as the tool result. The root must be selected unconditionally.
// By default the result is wrapped under the root response key.
func MCPFlatResponse() mcpDocumentOption { return mcpDocumentOption{} }

// MCPReadComplexity sets a fixed MCP query's complexity limit. The maximum
// must be a positive compile-time constant within Golem's fixed-read ceiling.
// This option leaves the application's GraphQL and other execution limits intact.
func MCPReadComplexity(_ uint32) mcpDocumentOption { return mcpDocumentOption{} }
