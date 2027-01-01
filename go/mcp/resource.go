package mcp

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/url"
	"strings"

	"github.com/eleven-am/golem/go/graphql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func resourceOutput(tool compiledTool, response graphql.Response, maximum int) *sdk.CallToolResult {
	unavailable := func() *sdk.CallToolResult {
		return toolError("INTERNAL_SERVER_ERROR", "MCP embedded resource could not be returned")
	}
	data, _ := response.Data.(map[string]any)
	resource, _ := data["resource"].(map[string]any)
	mimeType, _ := resource["mimeType"].(string)
	rawURI, _ := resource["uri"].(string)
	blob, isString := resource["blob"].(string)
	uri, err := url.Parse(rawURI)
	if len(resource) != 3 || mimeType != tool.embeddedResourceMIME || err != nil || !uri.IsAbs() ||
		!isString || len(blob)%4 != 0 || strings.ContainsAny(blob, "\r\n") {
		return unavailable()
	}
	metadata := maps.Clone(data)
	delete(metadata, "resource")
	result := toolOutput(tool, graphql.Response{Data: metadata}, maximum)
	if result == nil {
		return unavailable()
	}
	remaining := maximum - len(result.StructuredContent.(json.RawMessage))
	size := base64.StdEncoding.DecodedLen(len(blob))
	if strings.HasSuffix(blob, "=") {
		size--
	}
	if strings.HasSuffix(blob, "==") {
		size--
	}
	if size > remaining {
		return toolError("LIMIT_EXCEEDED", "MCP embedded resource exceeds the response byte limit")
	}
	content := make([]byte, base64.StdEncoding.DecodedLen(len(blob)))
	n, err := base64.StdEncoding.Strict().Decode(content, []byte(blob))
	if err != nil || n != size {
		return unavailable()
	}
	result.Content = []sdk.Content{&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: rawURI, MIMEType: mimeType, Blob: content[:n]}}}
	return result
}
