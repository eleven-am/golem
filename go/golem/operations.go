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
// Use MCPDocumentOptions to combine metadata with optional read settings.
func MCPDocument(_ *Operations, path, operationName string, _ mcpMetadataOption) {}

type mcpDocumentOption struct{}

// MCPDocumentOptions combines mandatory metadata and optional settings for one
// fixed MCP document. Pass it as the final argument to MCPDocument.
func MCPDocumentOptions(_ mcpMetadataOption, _ ...mcpDocumentOption) mcpMetadataOption {
	return mcpMetadataOption{}
}

// MCPFlatResponse publishes the single non-null object root of a fixed operation
// as the tool result. Use it in MCPDocumentOptions or a custom query's MCP options. The root must be selected unconditionally.
// By default the result is wrapped under the root response key.
func MCPFlatResponse() mcpDocumentOption { return mcpDocumentOption{} }

// MCPReadComplexity sets a fixed MCP query's complexity limit. The maximum
// must be a positive compile-time constant within Golem's fixed-read ceiling.
// This option leaves the application's GraphQL and other execution limits intact.
func MCPReadComplexity(_ uint32) mcpDocumentOption { return mcpDocumentOption{} }

// MCPJSONWire uses the application's enum values and JSON integers for BigInt
// in a fixed operation, omits null response fields, and rejects explicit null
// arguments. The ordinary GraphQL document and its coercion stay unchanged.
func MCPJSONWire() mcpDocumentOption { return mcpDocumentOption{} }

// MCPIntegerRange bounds a named Int variable in a fixed MCP JSON read.
func MCPIntegerRange(_ string, _, _ int32) mcpDocumentOption { return mcpDocumentOption{} }

// MCPPublicError declares an application error code and static public message
// for a fixed read. Catalog review covers changes to both strings.
func MCPPublicError(_ string, _ string) mcpDocumentOption { return mcpDocumentOption{} }

// MCPReplayReceipt selects a fixed read that returns a committed write's
// receipt under current caller policy. The argument receives the durable reference.
func MCPReplayReceipt(_ string, _ string) mcpDocumentOption { return mcpDocumentOption{} }

// MCPEmbeddedResource declares the MIME type of a flat fixed read's embedded
// resource. Use it in MCPDocumentOptions or a custom query's MCP options.
// The selected resource object supplies uri, mimeType and base64 blob.
func MCPEmbeddedResource(_ string) mcpDocumentOption { return mcpDocumentOption{} }

// MCPKeepNull preserves null for one JSON wire response field. The path uses
// the response aliases from the document root, such as "receipt.completedAt".
// Use [] after list aliases to refer to fields within their items.
func MCPKeepNull(_ string) mcpDocumentOption { return mcpDocumentOption{} }
