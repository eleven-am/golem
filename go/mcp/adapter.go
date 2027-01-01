// Package mcp serves the fixed tools embedded by a generated Golem app.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/eleven-am/golem/go/graphql"
	"github.com/eleven-am/golem/go/internal/mcpcontract"
	"github.com/eleven-am/golem/go/internal/mcpinput"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Backend is the application's generated catalog and fixed-operation executor.
type Backend[P any] interface {
	MCPCatalog() []byte
	ExecuteMCPTool(context.Context, P, string, map[string]any) graphql.Response
}

// WriteBackend is the application's optional consented mutation executor.
// Availability reports whether the fixed mutation has an app write boundary.
type WriteBackend[P any] interface {
	MCPWriteAvailable(name string) bool
	ExecuteMCPWrite(context.Context, P, string, string, map[string]any) graphql.MCPWriteResult
}

// Tool identifies a reviewed tool for the application's eligibility rule.
type Tool struct {
	Name            string
	Description     string
	OperationDigest string
}

// WriteKeyLocation is the single source of a tool's application-owned key.
type WriteKeyLocation string

const (
	WriteKeyArgument WriteKeyLocation = "argument"
	WriteKeyMetadata WriteKeyLocation = "metadata"
)

// WriteKeySource fixes the location and field name when the tool is registered.
type WriteKeySource struct {
	Location WriteKeyLocation
	Field    string
}

// Config supplies per-request identity and tool eligibility.
type Config[P any] struct {
	Backend          Backend[P]
	Name             string
	Version          string
	ResolvePrincipal func(*http.Request) (P, error)
	Eligible         func(context.Context, P, Tool) bool
	WriteKeys        map[string]WriteKeySource
	Timeout          time.Duration
	MaxRequestBytes  int64
	MaxResponseBytes int
}

type catalogTool struct {
	Tool
	Title       string `json:"title"`
	Annotations struct {
		ReadOnlyHint    *bool `json:"readOnlyHint"`
		DestructiveHint *bool `json:"destructiveHint"`
		IdempotentHint  *bool `json:"idempotentHint"`
		OpenWorldHint   *bool `json:"openWorldHint"`
	} `json:"annotations"`
	Operation            string                     `json:"operation"`
	JSONWire             bool                       `json:"jsonWire"`
	PublicErrors         map[string]string          `json:"publicErrors"`
	EmbeddedResourceMIME string                     `json:"embeddedResourceMimeType,omitempty"`
	ReceiptLookup        *mcpcontract.ReceiptLookup `json:"receiptLookup"`
	InputSchema          json.RawMessage            `json:"inputSchema"`
	OutputSchema         json.RawMessage            `json:"outputSchema"`
}

type compiledTool struct {
	metadata             Tool
	write                bool
	writeKey             WriteKeySource
	wire                 sdk.Tool
	input                *jsonschema.Resolved
	output               *jsonschema.Resolved
	jsonWire             *jsonWire
	publicErrors         map[string]string
	embeddedResourceMIME string
	receiptLookup        *mcpcontract.ReceiptLookup
	receiptRead          *compiledTool
}

type requestPrincipal[P any] struct{ value P }

var (
	toolNamePattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	toolDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// New constructs a stateless Streamable HTTP handler. Mutation tools require
// both an application write backend and a registered key source.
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
	writes, _ := config.Backend.(WriteBackend[P])
	writeKeys := config.WriteKeys
	if writes == nil {
		writeKeys = nil
	}
	tools, err := readCatalog(config.Backend.MCPCatalog(), writeKeys)
	if err != nil {
		return nil, err
	}
	key := new(byte)
	stream := sdk.NewStreamableHTTPHandler(func(request *http.Request) *sdk.Server {
		principal := request.Context().Value(key).(requestPrincipal[P]).value
		server := sdk.NewServer(&sdk.Implementation{Name: config.Name, Version: config.Version}, &sdk.ServerOptions{
			Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
			SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26"},
			SetCacheable: func(_ context.Context, _ sdk.Request, cache *sdk.Cacheable) {
				*cache = sdk.Cacheable{CacheScope: "private", TTLMs: 0}
			},
		})
		for _, tool := range tools {
			if toolEligible(request.Context(), config, writes, principal, tool) {
				server.AddTool(&tool.wire, func(ctx context.Context, call *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
					if tool.write {
						return executeWrite(ctx, config, writes, principal, tool, call.Params), nil
					}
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
		stream.ServeHTTP(&noStoreWriter{ResponseWriter: writer}, request.WithContext(context.WithValue(ctx, key, requestPrincipal[P]{value: principal})))
	})
	return http.NewCrossOriginProtection().Handler(handler), nil
}

// noStoreWriter enforces the cache policy at the first response write,
// after the SDK has set its transport headers.
type noStoreWriter struct {
	http.ResponseWriter
	started bool
}

func (writer *noStoreWriter) prepare() {
	if !writer.started {
		writer.Header().Set("Cache-Control", "private, no-store, no-transform")
		writer.started = true
	}
}

func (writer *noStoreWriter) WriteHeader(status int) {
	writer.prepare()
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *noStoreWriter) Write(body []byte) (int, error) {
	writer.prepare()
	return writer.ResponseWriter.Write(body)
}

func (writer *noStoreWriter) FlushError() error {
	writer.prepare()
	return http.NewResponseController(writer.ResponseWriter).Flush()
}

func (writer *noStoreWriter) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

func readCatalog(source []byte, writeKeys map[string]WriteKeySource) ([]compiledTool, error) {
	var catalog struct {
		FormatVersion int           `json:"formatVersion"`
		Tools         []catalogTool `json:"tools"`
	}
	if err := json.Unmarshal(source, &catalog); err != nil || catalog.FormatVersion != 2 || catalog.Tools == nil {
		return nil, errors.New("invalid or unsupported embedded MCP catalog")
	}
	var tools []compiledTool
	seen := map[string]bool{}
	registeredKeys := 0
	for _, entry := range catalog.Tools {
		if !toolNamePattern.MatchString(entry.Name) || !toolDigestPattern.MatchString(entry.OperationDigest) || entry.Description == "" || seen[entry.Name] {
			return nil, errors.New("invalid or duplicate tool in embedded MCP catalog")
		}
		seen[entry.Name] = true
		write := entry.Operation == "mutation"
		if entry.Operation != "query" && !write {
			return nil, fmt.Errorf("unsupported operation kind for MCP tool %q", entry.Name)
		}
		hints := entry.Annotations
		if strings.TrimSpace(entry.Title) == "" || hints.ReadOnlyHint == nil || hints.DestructiveHint == nil || hints.IdempotentHint == nil || hints.OpenWorldHint == nil {
			return nil, fmt.Errorf("MCP tool %q requires a nonblank title and all four boolean hints", entry.Name)
		}
		if write && len(entry.PublicErrors) != 0 || !write && entry.ReceiptLookup != nil {
			return nil, fmt.Errorf("invalid reviewed application errors or receipt lookup for MCP tool %q", entry.Name)
		}
		for code, message := range entry.PublicErrors {
			if err := mcpcontract.ValidatePublicError(code, message); err != nil {
				return nil, err
			}
		}
		if entry.EmbeddedResourceMIME != "" {
			if write {
				return nil, fmt.Errorf("MCP embedded resource tool %q requires a query", entry.Name)
			}
			if err := mcpcontract.ValidateResourceMIME(entry.EmbeddedResourceMIME); err != nil {
				return nil, fmt.Errorf("MCP tool %q: %w", entry.Name, err)
			}
		}
		if write && *hints.ReadOnlyHint {
			return nil, fmt.Errorf("MCP mutation %q requires readOnlyHint: false", entry.Name)
		}
		keySource, hasKey := writeKeys[entry.Name]
		if write && !hasKey {
			continue
		}
		if hasKey {
			if !write || keySource.Field == "" || keySource.Location != WriteKeyArgument && keySource.Location != WriteKeyMetadata {
				return nil, fmt.Errorf("invalid registered write key source for MCP tool %q", entry.Name)
			}
			registeredKeys++
		}
		input, err := resolveSchema(entry.InputSchema, true)
		if err != nil {
			return nil, fmt.Errorf("invalid input schema for MCP tool %q: %w", entry.Name, err)
		}
		if write && keySource.Location == WriteKeyArgument && input.Schema().Properties[keySource.Field] == nil {
			return nil, fmt.Errorf("registered write key argument %q is absent from MCP tool %q", keySource.Field, entry.Name)
		}
		output, err := resolveSchema(entry.OutputSchema, false)
		if err != nil {
			return nil, fmt.Errorf("invalid output schema for MCP tool %q: %w", entry.Name, err)
		}
		var wire *jsonWire
		if entry.JSONWire {
			wire, err = compileJSONWire(entry.InputSchema, entry.OutputSchema)
			if err != nil {
				return nil, fmt.Errorf("invalid JSON wire metadata for MCP tool %q: %w", entry.Name, err)
			}
		}
		tools = append(tools, compiledTool{
			metadata: entry.Tool, write: write, writeKey: keySource,
			wire: sdk.Tool{Name: entry.Name, Title: entry.Title, Description: entry.Description,
				InputSchema: entry.InputSchema, OutputSchema: entry.OutputSchema,
				Annotations: &sdk.ToolAnnotations{
					ReadOnlyHint: *hints.ReadOnlyHint, DestructiveHint: hints.DestructiveHint,
					IdempotentHint: *hints.IdempotentHint, OpenWorldHint: hints.OpenWorldHint,
				}},
			input: input, output: output, jsonWire: wire, publicErrors: entry.PublicErrors, receiptLookup: entry.ReceiptLookup, embeddedResourceMIME: entry.EmbeddedResourceMIME,
		})
	}
	if registeredKeys != len(writeKeys) {
		return nil, errors.New("MCP write key source names an unknown tool")
	}
	if err := bindReceiptReads(tools); err != nil {
		return nil, err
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

func executeRead[P any](ctx context.Context, config Config[P], principal P, tool compiledTool, raw json.RawMessage) *sdk.CallToolResult {
	if ctx.Err() != nil {
		return toolError("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	if !toolEligible(ctx, config, nil, principal, tool) {
		return toolError("NOT_FOUND", "MCP tool is unavailable")
	}
	input, err := toolInput(tool, raw)
	if err != nil {
		var failure *wireInputError
		if errors.As(err, &failure) {
			return wireFailure(failure.field, failure.reason, failure.message)
		}
		if tool.jsonWire != nil {
			return wireFailure("", "INVALID_VALUE", "MCP tool arguments do not match its input schema")
		}
		return toolError("BAD_USER_INPUT", "MCP tool arguments do not match its input schema")
	}
	var inputFailure *mcpinput.Capture
	if tool.jsonWire != nil || len(tool.publicErrors) != 0 {
		ctx, inputFailure = mcpinput.Start(ctx, tool.publicErrors)
	}
	response := config.Backend.ExecuteMCPTool(ctx, principal, tool.metadata.Name, input)
	if ctx.Err() != nil {
		return toolError("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	if len(response.Errors) != 0 {
		code := publicErrorCode(response.Errors)
		if len(response.Errors) == 1 && len(tool.publicErrors) != 0 {
			failure := responseErrorDetail(response.Errors[0])
			if message := tool.publicErrors[failure.Code]; message != "" && inputFailure.Matches(failure) {
				return publicWireFailure(failure.Code, "", "", message)
			}
		}
		if tool.jsonWire != nil && code == "BAD_USER_INPUT" {
			if result := tool.jsonWire.publicInputFailure(inputFailure, response.Errors[0]); result != nil {
				return result
			}
		}
		if code == semanticruntime.StaleGenerationCode {
			return toolError(code, semanticruntime.StaleGenerationMessage)
		}
		return toolError(code, "MCP tool execution failed")
	}
	if tool.embeddedResourceMIME != "" {
		return resourceOutput(tool, response, config.MaxResponseBytes)
	}
	result := toolOutput(tool, response, config.MaxResponseBytes)
	if result == nil {
		return toolError("INTERNAL_SERVER_ERROR", "MCP tool result could not be returned")
	}
	return result
}

func toolEligible[P any](ctx context.Context, config Config[P], writes WriteBackend[P], principal P, tool compiledTool) bool {
	return (!tool.write || (writes != nil && writes.MCPWriteAvailable(tool.metadata.Name))) &&
		config.Eligible(ctx, principal, tool.metadata)
}

func executeWrite[P any](ctx context.Context, config Config[P], writes WriteBackend[P], principal P, tool compiledTool, params *sdk.CallToolParamsRaw) *sdk.CallToolResult {
	refuse := func(code, message string) *sdk.CallToolResult {
		return writeMetadata(toolError(code, message), graphql.MCPWriteDenied, "", code)
	}
	if ctx.Err() != nil {
		return refuse("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	if !toolEligible(ctx, config, writes, principal, tool) {
		return refuse("NOT_FOUND", "MCP tool is unavailable")
	}
	input, err := toolInput(tool, params.Arguments)
	if err != nil {
		return refuse("BAD_USER_INPUT", "MCP tool arguments do not match its input schema")
	}
	if ctx.Err() != nil {
		return refuse("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	key, conflict := tool.writeKey.read(input, params.Meta)
	if conflict {
		return refuse("CONFLICT", "MCP write key sources disagree")
	}
	if strings.TrimSpace(key) == "" || len(key) > 1024 {
		return refuse("BAD_USER_INPUT", "MCP write requires a valid idempotency key")
	}

	outcome := writes.ExecuteMCPWrite(ctx, principal, tool.metadata.Name, key, input)
	var code, message string
	switch outcome.State {
	case graphql.MCPWriteCommitted:
		if outcome.Replayed {
			if tool.receiptRead == nil && outcome.Receipt != "" {
				result := &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "This write already committed. No previous result data was replayed."}}}
				return writeMetadata(result, outcome.State, outcome.Receipt, "")
			}
			outcome.Response = readWriteReceipt(ctx, config, principal, tool, outcome.Receipt)
		}
		if ctx.Err() == nil && len(outcome.Response.Errors) == 0 && outcome.Response.Data != nil {
			if result := toolOutput(tool, outcome.Response, config.MaxResponseBytes); result != nil {
				return writeMetadata(result, outcome.State, outcome.Receipt, "")
			}
		}
		code, message = "COMMITTED_RESULT_UNAVAILABLE", "MCP write committed but its result is unavailable"
	case graphql.MCPWritePending:
		code, message = "MCP_WRITE_PENDING", "MCP write is pending"
	case graphql.MCPWriteDenied:
		code, message = graphql.MCPWriteDeniedCode(outcome.Response.Errors), "MCP write was not applied"
		if len(outcome.Response.Errors) == 0 {
			code, message = "FORBIDDEN", "MCP write consent was denied"
		} else if code == semanticruntime.StaleGenerationCode {
			message = semanticruntime.StaleGenerationMessage
		} else if code == "FORBIDDEN" || code == "UNAUTHENTICATED" {
			message = "MCP write was denied"
		} else if len(outcome.Response.Errors) == 1 && outcome.Response.Errors[0].Extensions["code"] == "CONFLICT" {
			code, message = "CONFLICT", "MCP write conflicts with existing state"
		}
	default:
		outcome.State = graphql.MCPWriteUnknown
		code, message = "MCP_WRITE_UNKNOWN", "MCP write outcome is unknown"
	}
	return writeMetadata(toolError(code, message), outcome.State, outcome.Receipt, code)
}

func (source WriteKeySource) read(arguments, metadata map[string]any) (string, bool) {
	argument, hasArgument := arguments[source.Field]
	meta, hasMeta := metadata[source.Field]
	argKey, argIsString := argument.(string)
	metaKey, metaIsString := meta.(string)
	if hasArgument && hasMeta && (!argIsString || !metaIsString || argKey != metaKey) {
		return "", true
	}
	if source.Location == WriteKeyArgument {
		return argKey, false
	}
	return metaKey, false
}

func writeMetadata(result *sdk.CallToolResult, state graphql.MCPWriteState, receipt, code string) *sdk.CallToolResult {
	if state == graphql.MCPWriteDenied {
		receipt = ""
	}
	metadata := map[string]string{"state": string(state), "receipt": receipt}
	if code != "" {
		metadata["code"] = code
	}
	result.Meta = sdk.Meta{"golem": metadata}
	return result
}

func publicErrorCode(errors []graphql.Error) string {
	if len(errors) == 1 {
		code, _ := errors[0].Extensions["code"].(string)
		switch code {
		case "BAD_REQUEST", "BAD_USER_INPUT", "FORBIDDEN", "GRAPHQL_VALIDATION_FAILED",
			"INPUT_LIMIT_EXCEEDED", "LIMIT_EXCEEDED", "NOT_FOUND", "QUERY_LIMIT_EXCEEDED", "SERVICE_UNAVAILABLE", "UNAUTHENTICATED", semanticruntime.StaleGenerationCode:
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
