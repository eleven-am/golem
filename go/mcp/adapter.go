// Package mcp serves the fixed read tools embedded by a generated Golem app.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/eleven-am/golem/go/graphql"
	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Backend is the application's generated catalog and fixed-operation executor.
type Backend[P any] interface {
	MCPCatalog() []byte
	ExecuteMCPTool(context.Context, P, string, map[string]any) graphql.Response
}

// Tool identifies a reviewed read tool for the application's eligibility rule.
type Tool struct {
	Name            string
	Description     string
	OperationDigest string
}

// Config supplies per-request identity and tool eligibility.
type Config[P any] struct {
	Backend          Backend[P]
	Name             string
	Version          string
	ResolvePrincipal func(*http.Request) (P, error)
	Eligible         func(context.Context, P, Tool) bool
	Timeout          time.Duration
	MaxRequestBytes  int64
	MaxResponseBytes int
}

type catalogTool struct {
	Tool
	Operation    string          `json:"operation"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema"`
}

type readTool struct {
	metadata Tool
	wire     sdk.Tool
	input    *jsonschema.Resolved
	output   *jsonschema.Resolved
}

type requestPrincipal[P any] struct{ value P }

var (
	toolNamePattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	toolDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// New constructs a stateless Streamable HTTP handler. This adapter publishes
// read tools; mutation tools are unavailable until write admission is enabled.
func New[P any](config Config[P]) (http.Handler, error) {
	if config.Backend == nil || config.ResolvePrincipal == nil || config.Eligible == nil ||
		config.Name == "" || config.Version == "" {
		return nil, errors.New("MCP requires a backend, server identity, principal resolver and eligibility predicate")
	}
	if config.Timeout < 0 || config.MaxRequestBytes < 0 || config.MaxResponseBytes < 0 {
		return nil, errors.New("MCP limits cannot be negative")
	}
	if config.Timeout == 0 {
		config.Timeout = 15 * time.Second
	}
	if config.MaxRequestBytes == 0 {
		config.MaxRequestBytes = sdk.DefaultMaxRequestBodyBytes
	}
	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = 4 << 20
	}
	tools, err := readCatalog(config.Backend.MCPCatalog())
	if err != nil {
		return nil, err
	}
	key := new(byte)
	stream := sdk.NewStreamableHTTPHandler(func(request *http.Request) *sdk.Server {
		principal := request.Context().Value(key).(requestPrincipal[P]).value
		server := sdk.NewServer(&sdk.Implementation{Name: config.Name, Version: config.Version}, &sdk.ServerOptions{
			Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
			SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26"},
		})
		for _, tool := range tools {
			if config.Eligible(request.Context(), principal, tool.metadata) {
				server.AddTool(&tool.wire, func(ctx context.Context, call *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
					return executeRead(ctx, config, principal, tool, call.Params.Arguments), nil
				})
			}
		}
		return server
	}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: config.MaxRequestBytes})
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(request.Context(), config.Timeout)
		defer cancel()
		request = request.WithContext(ctx)
		principal, err := config.ResolvePrincipal(request)
		if err != nil {
			http.Error(writer, "MCP authentication failed", http.StatusUnauthorized)
			return
		}
		stream.ServeHTTP(writer, request.WithContext(context.WithValue(ctx, key, requestPrincipal[P]{value: principal})))
	})
	return http.NewCrossOriginProtection().Handler(handler), nil
}

func readCatalog(source []byte) ([]readTool, error) {
	var catalog struct {
		FormatVersion int           `json:"formatVersion"`
		Tools         []catalogTool `json:"tools"`
	}
	if err := json.Unmarshal(source, &catalog); err != nil || catalog.FormatVersion != 1 || catalog.Tools == nil {
		return nil, errors.New("invalid or unsupported embedded MCP catalog")
	}
	var tools []readTool
	seen := map[string]bool{}
	for _, entry := range catalog.Tools {
		if !toolNamePattern.MatchString(entry.Name) || !toolDigestPattern.MatchString(entry.OperationDigest) || entry.Description == "" || seen[entry.Name] {
			return nil, errors.New("invalid or duplicate tool in embedded MCP catalog")
		}
		seen[entry.Name] = true
		if entry.Operation == "mutation" {
			continue
		}
		if entry.Operation != "query" {
			return nil, fmt.Errorf("unsupported operation kind for MCP tool %q", entry.Name)
		}
		input, err := resolveSchema(entry.InputSchema, true)
		if err != nil {
			return nil, fmt.Errorf("invalid input schema for MCP tool %q: %w", entry.Name, err)
		}
		output, err := resolveSchema(entry.OutputSchema, false)
		if err != nil {
			return nil, fmt.Errorf("invalid output schema for MCP tool %q: %w", entry.Name, err)
		}
		tools = append(tools, readTool{
			metadata: entry.Tool,
			wire: sdk.Tool{Name: entry.Name, Description: entry.Description,
				InputSchema: entry.InputSchema, OutputSchema: entry.OutputSchema},
			input: input, output: output,
		})
	}
	return tools, nil
}

func resolveSchema(raw json.RawMessage, object bool) (*jsonschema.Resolved, error) {
	var schema *jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, err
	}
	if schema == nil || (object && schema.Type != "object") {
		return nil, errors.New("expected a schema with an object input")
	}
	return schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
}

func executeRead[P any](ctx context.Context, config Config[P], principal P, tool readTool, raw json.RawMessage) *sdk.CallToolResult {
	if ctx.Err() != nil {
		return toolError("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	if !config.Eligible(ctx, principal, tool.metadata) {
		return toolError("NOT_FOUND", "MCP tool is unavailable")
	}
	input := map[string]any{}
	if len(raw) != 0 {
		if err := exactJSON(raw, &input); err != nil || input == nil {
			return toolError("BAD_USER_INPUT", "MCP tool arguments do not match its input schema")
		}
	}
	if err := validateJSONValue(tool.input, input); err != nil {
		return toolError("BAD_USER_INPUT", "MCP tool arguments do not match its input schema")
	}
	response := config.Backend.ExecuteMCPTool(ctx, principal, tool.metadata.Name, input)
	if ctx.Err() != nil {
		return toolError("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	if len(response.Errors) != 0 {
		return toolError(publicErrorCode(response.Errors), "MCP tool execution failed")
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil || len(encoded) > config.MaxResponseBytes {
		return toolError("INTERNAL_SERVER_ERROR", "MCP tool result could not be returned")
	}
	var output any
	if err := exactJSON(encoded, &output); err != nil || validateJSONValue(tool.output, output) != nil {
		return toolError("INTERNAL_SERVER_ERROR", "MCP tool result could not be returned")
	}
	return &sdk.CallToolResult{
		StructuredContent: json.RawMessage(encoded),
		Content:           []sdk.Content{&sdk.TextContent{Text: string(encoded)}},
	}
}

func exactJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func validateJSONValue(schema *jsonschema.Resolved, value any) error {
	normalized, err := validationValue(value)
	if err != nil {
		return err
	}
	return schema.Validate(normalized)
}

func validationValue(value any) (any, error) {
	switch value := value.(type) {
	case json.Number:
		if number, err := value.Int64(); err == nil {
			return number, nil
		}
		if number, err := strconv.ParseUint(value.String(), 10, 64); err == nil {
			return number, nil
		}
		return value.Float64()
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, element := range value {
			normalized, err := validationValue(element)
			if err != nil {
				return nil, err
			}
			result[key] = normalized
		}
		return result, nil
	case []any:
		result := make([]any, len(value))
		for index, element := range value {
			normalized, err := validationValue(element)
			if err != nil {
				return nil, err
			}
			result[index] = normalized
		}
		return result, nil
	default:
		return value, nil
	}
}

func publicErrorCode(errors []graphql.Error) string {
	if len(errors) == 1 {
		code, _ := errors[0].Extensions["code"].(string)
		switch code {
		case "BAD_REQUEST", "BAD_USER_INPUT", "FORBIDDEN", "GRAPHQL_VALIDATION_FAILED",
			"INPUT_LIMIT_EXCEEDED", "LIMIT_EXCEEDED", "NOT_FOUND", "QUERY_LIMIT_EXCEEDED", "SERVICE_UNAVAILABLE", "UNAUTHENTICATED":
			return code
		}
	}
	return "INTERNAL_SERVER_ERROR"
}

func toolError(code, message string) *sdk.CallToolResult {
	return &sdk.CallToolResult{
		IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: message}},
		Meta: sdk.Meta{"golem": map[string]string{"code": code}},
	}
}
