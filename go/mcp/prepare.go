package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/eleven-am/golem/go/graphql"
)

type writePreparationBackend interface {
	PrepareMCPWrite(context.Context, string, string, map[string]any) (graphql.MCPWriteAttempt, []graphql.Error)
}

// WritePreparer validates proposed writes with the same reviewed tool catalog,
// eligibility rule and key sources as the MCP handler.
type WritePreparer[P any] struct {
	config  Config[P]
	writes  WriteBackend[P]
	backend writePreparationBackend
	tools   map[string]compiledTool
}

// NewWritePreparer binds the handler configuration to the generated runtime's
// side-effect-free write validation. The application supplies a verified
// principal to Prepare and remains responsible for recording consent.
func NewWritePreparer[P any](config Config[P]) (*WritePreparer[P], error) {
	writes, writeOK := config.Backend.(WriteBackend[P])
	backend, prepareOK := config.Backend.(writePreparationBackend)
	if !writeOK || !prepareOK || config.Eligible == nil {
		return nil, errors.New("MCP write preparation requires a generated write backend and eligibility predicate")
	}
	tools, err := readCatalog(config.Backend.MCPCatalog(), config.WriteKeys)
	if err != nil {
		return nil, err
	}
	preparer := &WritePreparer[P]{config: config, writes: writes, backend: backend, tools: make(map[string]compiledTool)}
	for _, tool := range tools {
		if tool.write {
			preparer.tools[tool.metadata.Name] = tool
		}
	}
	return preparer, nil
}

// Prepare validates a proposed call for consent without starting a transaction,
// consuming consent, or running the operation. Bind approval to the verified
// principal and returned attempt, then compare them again in Claim.
func (preparer *WritePreparer[P]) Prepare(ctx context.Context, principal P, name string, arguments json.RawMessage, metadata map[string]any) (graphql.MCPWriteAttempt, []graphql.Error) {
	tool, exists := preparer.tools[name]
	if !exists {
		failure := writeInputFailure{"NOT_FOUND", "MCP tool is unavailable"}
		return graphql.MCPWriteAttempt{}, []graphql.Error{failure.graphqlError()}
	}
	input, key, failure := prepareWriteInput(ctx, preparer.config, preparer.writes, principal, tool, arguments, metadata)
	if failure != nil {
		return graphql.MCPWriteAttempt{}, []graphql.Error{failure.graphqlError()}
	}
	return preparer.backend.PrepareMCPWrite(ctx, name, key, input)
}

func prepareWriteInput[P any](ctx context.Context, config Config[P], writes WriteBackend[P], principal P, tool compiledTool, arguments json.RawMessage, metadata map[string]any) (map[string]any, string, *writeInputFailure) {
	refuse := func(code, message string) (map[string]any, string, *writeInputFailure) {
		return nil, "", &writeInputFailure{code, message}
	}
	if ctx == nil || ctx.Err() != nil {
		return refuse("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	if !toolEligible(ctx, config, writes, principal, tool) {
		return refuse("NOT_FOUND", "MCP tool is unavailable")
	}
	input, err := toolInput(tool, arguments)
	if err != nil {
		return refuse("BAD_USER_INPUT", "MCP tool arguments do not match its input schema")
	}
	if ctx.Err() != nil {
		return refuse("DEADLINE_EXCEEDED", "MCP tool request was cancelled or timed out")
	}
	key, conflict := tool.writeKey.read(input, metadata)
	if conflict {
		return refuse("CONFLICT", "MCP write key sources disagree")
	}
	if strings.TrimSpace(key) == "" || len(key) > 1024 {
		return refuse("BAD_USER_INPUT", "MCP write requires a valid idempotency key")
	}
	return input, key, nil
}

type writeInputFailure struct {
	code, message string
}

func (failure writeInputFailure) graphqlError() graphql.Error {
	return graphql.Error{Message: failure.message, Extensions: map[string]any{"code": failure.code}}
}
