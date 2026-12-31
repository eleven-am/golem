package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	policyschema "github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// MCPFixedTool is a generated operation registered by name. Callers of the
// runtime supply variables only.
type MCPFixedTool struct {
	Name          string
	Document      string
	OperationName string
	Private       bool
	Page          *MCPPage
}

type mcpOperation[P any] struct {
	server         *Server[P]
	request        Request
	page           *MCPPage
	flatRoot       string
	readComplexity int
	digest         string
}

// MCPRuntime dispatches fixed application operations for an MCP adapter.
type MCPRuntime[P any] struct {
	catalog       []byte
	catalogDigest string
	reads         map[string]mcpOperation[P]
	writes        map[string]mcpOperation[P]
	writeBoundary MCPWriteBoundary[P]
}

// NewMCPRuntime binds an immutable catalog to the application's existing
// public and private execution paths. Supply one non-nil app-owned boundary
// to enable writes. More than one boundary returns an error.
func NewMCPRuntime[P any](catalog []byte, tools []MCPFixedTool, public, private *Server[P], writes ...MCPWriteBoundary[P]) (*MCPRuntime[P], error) {
	return newMCPRuntime(catalog, tools, public, private, nil, writes)
}

// NewGeneratedMCPRuntime binds generated fixed-read options in the catalog to
// the exact operation documents used by the application's MCP runtime.
func NewGeneratedMCPRuntime[P any](catalog []byte, tools []MCPFixedTool, public, private *Server[P], writes ...MCPWriteBoundary[P]) (*MCPRuntime[P], error) {
	var metadata struct {
		Tools []struct {
			Name string
			mcpReadOptions
		}
	}
	if err := json.Unmarshal(catalog, &metadata); err != nil {
		return nil, fmt.Errorf("decode generated MCP catalog: %w", err)
	}
	options := make(map[string]mcpReadOptions)
	for _, entry := range metadata.Tools {
		if entry.FlatRoot == "" && entry.ReadComplexity == 0 {
			continue
		}
		if _, exists := options[entry.Name]; exists {
			return nil, fmt.Errorf("duplicate read options for MCP tool %q", entry.Name)
		}
		options[entry.Name] = entry.mcpReadOptions
	}
	return newMCPRuntime(catalog, tools, public, private, options, writes)
}

type mcpReadOptions struct {
	OperationDigest string
	FlatRoot        string
	ReadComplexity  uint32
}

func newMCPRuntime[P any](catalog []byte, tools []MCPFixedTool, public, private *Server[P], options map[string]mcpReadOptions, writes []MCPWriteBoundary[P]) (*MCPRuntime[P], error) {
	if len(writes) > 1 {
		return nil, fmt.Errorf("MCP runtime accepts one write boundary")
	}
	runtime := &MCPRuntime[P]{catalog: bytes.Clone(catalog), catalogDigest: fixedMCPDigest(catalog), reads: make(map[string]mcpOperation[P]), writes: make(map[string]mcpOperation[P])}
	if len(writes) == 1 {
		runtime.writeBoundary = writes[0]
	}
	names := make(map[string]bool)
	for _, tool := range tools {
		if tool.Name == "" || tool.OperationName == "" || names[tool.Name] {
			return nil, fmt.Errorf("MCP tool requires a unique name and a named operation")
		}
		names[tool.Name] = true
		document, err := parser.ParseQuery(&ast.Source{Input: tool.Document})
		if err != nil {
			return nil, fmt.Errorf("parse MCP tool %q: %w", tool.Name, err)
		}
		if len(document.Operations) != 1 || document.Operations[0].Name != tool.OperationName {
			return nil, fmt.Errorf("MCP tool %q requires exactly one fixed operation", tool.Name)
		}
		kind := document.Operations[0].Operation
		digest := fixedMCPDigest([]byte(tool.Document))
		readOptions, configured := options[tool.Name]
		if configured {
			if tool.Page != nil || readOptions.OperationDigest != digest || kind != ast.Query && readOptions.ReadComplexity != 0 {
				return nil, fmt.Errorf("MCP tool %q read options must match the generated fixed operation", tool.Name)
			}
			if readOptions.ReadComplexity > graphqlschema.MaxFixedMCPReadComplexity {
				return nil, fmt.Errorf("MCP tool %q exceeds the fixed read complexity ceiling of %d", tool.Name, graphqlschema.MaxFixedMCPReadComplexity)
			}
			delete(options, tool.Name)
		}
		if kind == ast.Mutation && runtime.writeBoundary == nil {
			continue
		}
		if kind != ast.Query && kind != ast.Mutation {
			return nil, fmt.Errorf("MCP tool %q must be a query or mutation", tool.Name)
		}
		server := public
		if tool.Private {
			server = private
		}
		if server == nil {
			return nil, fmt.Errorf("MCP tool %q has no matching GraphQL executor", tool.Name)
		}
		page, err := cloneMCPPage(tool.Page)
		if err != nil {
			return nil, fmt.Errorf("MCP tool %q: %w", tool.Name, err)
		}
		entry := mcpOperation[P]{server: server, request: Request{Query: tool.Document, OperationName: tool.OperationName}, page: page, flatRoot: readOptions.FlatRoot, readComplexity: int(readOptions.ReadComplexity), digest: digest}
		if kind == ast.Mutation {
			if page != nil {
				return nil, fmt.Errorf("MCP mutation %q cannot page results", tool.Name)
			}
			switch server.executor.(type) {
			case *generatedExecutor[P], mcpPrivateExecutor[P]:
			default:
				return nil, fmt.Errorf("MCP mutation %q requires the generated write executor", tool.Name)
			}
			runtime.writes[tool.Name] = entry
		} else {
			runtime.reads[tool.Name] = entry
		}
	}
	if len(options) != 0 {
		return nil, fmt.Errorf("generated MCP read options name an unknown tool")
	}
	return runtime, nil
}

// MCPCatalog returns a copy of the metadata embedded with the fixed operations.
func (runtime *MCPRuntime[P]) MCPCatalog() []byte {
	return bytes.Clone(runtime.catalog)
}

// ExecuteMCPTool executes one registered query through the ordinary GraphQL
// request boundary. The adapter supplies the authenticated principal and
// applies eligibility and the tool's published input schema before calling.
func (runtime *MCPRuntime[P]) ExecuteMCPTool(ctx context.Context, principal P, name string, variables map[string]any) Response {
	entry, ok := runtime.reads[name]
	if !ok {
		return Response{Errors: []Error{publicError("NOT_FOUND", "MCP tool is unavailable")}}
	}
	request := entry.request
	if entry.page != nil {
		args, count, err := entry.page.arguments(name, variables)
		if err != nil {
			return Response{Errors: []Error{publicError("BAD_USER_INPUT", err.Error())}}
		}
		request.Variables = args
		return entry.page.response(name, count, entry.server.Execute(ctx, principal, request))
	}
	request.Variables = variables
	response := decodedResponse(entry.server.executeWithReadComplexity(ctx, principal, request, false, nil, entry.readComplexity))
	return entry.projectResponse(ctx, response)
}

func (entry mcpOperation[P]) projectResponse(ctx context.Context, response Response) Response {
	if entry.flatRoot == "" || len(response.Errors) != 0 {
		return response
	}
	data, _ := response.Data.(map[string]any)
	value, object := data[entry.flatRoot].(map[string]any)
	if len(data) != 1 || !object || value == nil {
		entry.server.config.ReportInternalError(ctx, fmt.Errorf("MCP tool %q returned no object for response key %q", entry.request.OperationName, entry.flatRoot))
		return Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "internal server error")}}
	}
	response.Data = value
	return response
}

type mcpPrivateExecutor[P any] struct{ Executor[P] }

// NewGeneratedMCPServer builds the private execution view for generated code.
// Its contract sidecar has the same physical ModelIR as the verified public
// bundle. The returned server is for the generated fixed-tool runtime only.
func NewGeneratedMCPServer[P any](sdl string, privateContract []byte, config Config[P], executorConfig GeneratedExecutorConfig[P]) (*Server[P], error) {
	if sdl == "" {
		return nil, fmt.Errorf("private MCP execution schema is required")
	}
	compilation, err := policyschema.DecodeActive(executorConfig.Bundle)
	if err != nil {
		return nil, err
	}
	var contract compilerir.ContractIR
	if err := json.Unmarshal(privateContract, &contract); err != nil {
		return nil, fmt.Errorf("decode private MCP contract: %w", err)
	}
	canonical, err := compilerir.CanonicalContract(contract)
	if err != nil || !bytes.Equal(canonical, privateContract) {
		return nil, fmt.Errorf("private MCP contract must be canonical")
	}
	compilation.Contract = contract
	if err := compilerir.ValidateDataIncarnation(compilation); err != nil {
		return nil, err
	}
	executorConfig.Limits = config.Limits
	executor, err := newGeneratedExecutor(executorConfig, compilation, sdl)
	if err != nil {
		return nil, err
	}
	config.Bundle = golem.SchemaBundle{}
	config.Introspection = false
	config.ExecutableSchema = nil
	if config.PrincipalFromContext == nil {
		config.PrincipalFromContext = func(context.Context) (P, bool) { var zero P; return zero, false }
	}
	// The MCP in-process endpoint uses the actual App identity above but has
	// no browser capability handshake or public contract exposure.
	return NewServer(sdl, config, mcpPrivateExecutor[P]{executor})
}
