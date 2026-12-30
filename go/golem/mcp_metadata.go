package golem

// MCPToolMetadata describes a tool in its MCP catalog and tools/list response.
// The hints are descriptive and do not control tool execution or authorization.
type MCPToolMetadata struct {
	Title           string
	ReadOnlyHint    bool
	DestructiveHint bool
	IdempotentHint  bool
	OpenWorldHint   bool
}

type mcpMetadataOption struct{}

func (mcpMetadataOption) mcpOption()    {}
func (mcpMetadataOption) customOption() {}

// MCPMetadata supplies required metadata for one tool. Pass a direct keyed
// MCPToolMetadata literal that explicitly sets every field. Place this option
// inside MCPConfigure, alongside MCP on a custom operation, or in MCPDocument.
func MCPMetadata(_ MCPToolMetadata) mcpMetadataOption { return mcpMetadataOption{} }
