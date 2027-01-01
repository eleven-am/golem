// Package graphql provides Golem's bounded caller-only GraphQL transport. The
// generated application supplies the identity-aware executor; this package
// owns HTTP, request isolation, principal extraction, limits, and safe errors.
package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	gqlgengraphql "github.com/99designs/gqlgen/graphql"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	"github.com/eleven-am/golem/go/internal/commitreport"
	"github.com/eleven-am/golem/go/internal/dataincarnation"
	"github.com/eleven-am/golem/go/internal/mcpinput"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/internal/pagecontract"
	policyschema "github.com/eleven-am/golem/go/internal/policy/schema"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	"github.com/eleven-am/golem/go/observe"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
	"github.com/vektah/gqlparser/v2/lexer"
	_ "github.com/vektah/gqlparser/v2/validator/rules"
)

type Limits struct {
	MaxRequestBytes, MaxVariableBytes, MaxTokens, MaxASTNodes, MaxFragments                int
	MaxDepth, MaxSelectedFields, MaxAliases, MaxInputDepth, MaxInputNodes                  int
	MaxListItems, MaxComplexity, MaxPageSize, MaxResolverConcurrency, MaxComputedBatchSize int
	MaxGroups, MaxHydratedRows, MaxResultBytes                                             int
}

var defaultLimits = Limits{
	MaxRequestBytes:        1 << 20,
	MaxVariableBytes:       512 << 10,
	MaxTokens:              16_384,
	MaxASTNodes:            8_192,
	MaxFragments:           64,
	MaxDepth:               12,
	MaxSelectedFields:      256,
	MaxAliases:             128,
	MaxInputDepth:          16,
	MaxInputNodes:          8_192,
	MaxListItems:           1_000,
	MaxComplexity:          10_000,
	MaxPageSize:            500,
	MaxResolverConcurrency: 64,
	MaxComputedBatchSize:   256,
	MaxGroups:              10_000,
	MaxHydratedRows:        1_000,
	MaxResultBytes:         16 << 20, // Fits the client's recovery fixture: 80 rows with 200 KB bodies.
}

var hardLimits = Limits{
	MaxRequestBytes:        8 << 20,
	MaxVariableBytes:       4 << 20,
	MaxTokens:              65_536,
	MaxASTNodes:            32_768,
	MaxFragments:           256,
	MaxDepth:               32,
	MaxSelectedFields:      2_048,
	MaxAliases:             1_024,
	MaxInputDepth:          32,
	MaxInputNodes:          32_768,
	MaxListItems:           10_000,
	MaxComplexity:          100_000,
	MaxPageSize:            1_000,
	MaxResolverConcurrency: 256,
	MaxComputedBatchSize:   4_096,
	MaxGroups:              10_000,
	MaxHydratedRows:        10_000,
	MaxResultBytes:         16 << 20,
}

type limitBound struct {
	name    string
	field   func(*Limits) *int
	code    string
	subject string
}

const (
	queryLimitCode = "QUERY_LIMIT_EXCEEDED"
	inputLimitCode = "INPUT_LIMIT_EXCEEDED"
)

var limitBounds = []limitBound{
	{"MaxRequestBytes", func(limits *Limits) *int { return &limits.MaxRequestBytes }, queryLimitCode, "GraphQL request exceeds"},
	{"MaxVariableBytes", func(limits *Limits) *int { return &limits.MaxVariableBytes }, inputLimitCode, "GraphQL variables exceed"},
	{"MaxTokens", func(limits *Limits) *int { return &limits.MaxTokens }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxASTNodes", func(limits *Limits) *int { return &limits.MaxASTNodes }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxFragments", func(limits *Limits) *int { return &limits.MaxFragments }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxDepth", func(limits *Limits) *int { return &limits.MaxDepth }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxSelectedFields", func(limits *Limits) *int { return &limits.MaxSelectedFields }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxAliases", func(limits *Limits) *int { return &limits.MaxAliases }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxInputDepth", func(limits *Limits) *int { return &limits.MaxInputDepth }, inputLimitCode, "GraphQL input exceeds"},
	{"MaxInputNodes", func(limits *Limits) *int { return &limits.MaxInputNodes }, inputLimitCode, "GraphQL input exceeds"},
	{"MaxListItems", func(limits *Limits) *int { return &limits.MaxListItems }, inputLimitCode, "GraphQL input exceeds"},
	{"MaxComplexity", func(limits *Limits) *int { return &limits.MaxComplexity }, queryLimitCode, "GraphQL query exceeds"},
	{"MaxPageSize", func(limits *Limits) *int { return &limits.MaxPageSize }, "", ""},
	{"MaxResolverConcurrency", func(limits *Limits) *int { return &limits.MaxResolverConcurrency }, "", ""},
	{"MaxComputedBatchSize", func(limits *Limits) *int { return &limits.MaxComputedBatchSize }, "", ""},
	{"MaxGroups", func(limits *Limits) *int { return &limits.MaxGroups }, "", ""},
	{"MaxHydratedRows", func(limits *Limits) *int { return &limits.MaxHydratedRows }, "", ""},
	{"MaxResultBytes", func(limits *Limits) *int { return &limits.MaxResultBytes }, "", ""},
}

var (
	limitRequestBytes   = boundNamed("MaxRequestBytes")
	limitVariableBytes  = boundNamed("MaxVariableBytes")
	limitTokens         = boundNamed("MaxTokens")
	limitASTNodes       = boundNamed("MaxASTNodes")
	limitFragments      = boundNamed("MaxFragments")
	limitDepth          = boundNamed("MaxDepth")
	limitSelectedFields = boundNamed("MaxSelectedFields")
	limitAliases        = boundNamed("MaxAliases")
	limitInputDepth     = boundNamed("MaxInputDepth")
	limitInputNodes     = boundNamed("MaxInputNodes")
	limitListItems      = boundNamed("MaxListItems")
	limitComplexity     = boundNamed("MaxComplexity")
	limitSchemaRoots    = &limitBound{name: "MaxSchemaRoots", code: queryLimitCode, subject: "GraphQL query exceeds"}
	limitTypeRoots      = &limitBound{name: "MaxTypeRoots", code: queryLimitCode, subject: "GraphQL query exceeds"}
)

func boundNamed(name string) *limitBound {
	for index := range limitBounds {
		if limitBounds[index].name == name {
			return &limitBounds[index]
		}
	}
	panic("unknown GraphQL limit " + name)
}

func (limits Limits) valueOf(bound *limitBound) int { return *bound.field(&limits) }

func limitError(bound *limitBound, max int, cost *int) Error {
	failure := publicError(bound.code, fmt.Sprintf("%s %s (%d)", bound.subject, bound.name, max))
	if cost != nil {
		failure.Message = fmt.Sprintf("GraphQL query complexity %d exceeds %s (%d)", *cost, bound.name, max)
		failure.Extensions["cost"] = *cost
	}
	failure.Extensions["limit"] = bound.name
	failure.Extensions["max"] = max
	return failure
}

const (
	maxValidationErrors = 8
	maxErrorLocations   = 4
)

var validationTemplates = map[string]string{
	"FieldsOnCorrectType":          "GraphQL field does not exist on the selected type",
	"FragmentsOnCompositeTypes":    "GraphQL fragment must be on an object, interface or union type",
	"KnownArgumentNames":           "GraphQL argument is not defined for this field or directive",
	"KnownDirectives":              "GraphQL directive is unknown or not allowed here",
	"KnownFragmentNames":           "GraphQL fragment is not defined",
	"KnownRootType":                "GraphQL operation type is not supported by this schema",
	"KnownTypeNames":               "GraphQL type is unknown",
	"LoneAnonymousOperation":       "GraphQL anonymous operation must be the only operation",
	"MaxIntrospectionDepth":        "GraphQL introspection selection is nested too deeply",
	"NoFragmentCycles":             "GraphQL fragments must not form a cycle",
	"NoUndefinedVariables":         "GraphQL variable is used but not defined",
	"NoUnusedFragments":            "GraphQL fragment is defined but not used",
	"NoUnusedVariables":            "GraphQL variable is defined but not used",
	"OverlappingFieldsCanBeMerged": "GraphQL fields conflict and cannot be merged",
	"PossibleFragmentSpreads":      "GraphQL fragment cannot be spread in this position",
	"ProvidedRequiredArguments":    "GraphQL required argument is missing",
	"ScalarLeafs":                  "GraphQL field selection does not match its type",
	"SingleFieldSubscriptions":     "GraphQL subscription must select exactly one root field",
	"UniqueArgumentNames":          "GraphQL argument is provided more than once",
	"UniqueDirectivesPerLocation":  "GraphQL directive is repeated at one location",
	"UniqueFragmentNames":          "GraphQL fragment name is defined more than once",
	"UniqueInputFieldNames":        "GraphQL input object field is provided more than once",
	"UniqueOperationNames":         "GraphQL operation name is defined more than once",
	"UniqueVariableNames":          "GraphQL variable name is defined more than once",
	"ValuesOfCorrectType":          "GraphQL value has the wrong type",
	"VariablesAreInputTypes":       "GraphQL variable must have an input type",
	"VariablesInAllowedPosition":   "GraphQL variable type does not fit its position",
}

func presentValidationErrors(list gqlerror.List) []Error {
	shown := list
	if len(shown) > maxValidationErrors {
		shown = shown[:maxValidationErrors]
	}
	presented := make([]Error, 0, len(shown)+1)
	for _, item := range shown {
		failure := invalidDocumentError()
		if message, known := validationTemplates[item.Rule]; known {
			failure.Message = message
			failure.Extensions["rule"] = item.Rule
		}
		for _, location := range item.Locations {
			if len(failure.Locations) == maxErrorLocations {
				break
			}
			failure.Locations = append(failure.Locations, Location{Line: location.Line, Column: location.Column})
		}
		presented = append(presented, failure)
	}
	if omitted := len(list) - len(shown); omitted != 0 {
		noun := "errors"
		if omitted == 1 {
			noun = "error"
		}
		presented = append(presented, publicError("GRAPHQL_VALIDATION_FAILED", fmt.Sprintf("and %d more validation %s", omitted, noun)))
	}
	return presented
}

func invalidDocumentError() Error {
	return publicError("GRAPHQL_VALIDATION_FAILED", "GraphQL document is invalid")
}

func NormalizeLimits(input Limits) (Limits, error) {
	result := input
	defaults, maximums := defaultLimits, hardLimits
	for _, bound := range limitBounds {
		value := bound.field(&result)
		maximum := *bound.field(&maximums)
		if *value == 0 {
			*value = *bound.field(&defaults)
		}
		if *value < 1 || *value > maximum {
			return Limits{}, fmt.Errorf("GraphQL limit %s is %d, outside the portable range 1..%d", bound.name, *value, maximum)
		}
	}
	return result, nil
}

type Config[P any] struct {
	// Bundle carries authoritative capability requirements for generated contracts.
	Bundle               golem.SchemaBundle
	PrincipalFromContext func(context.Context) (P, bool)
	Limits               Limits
	Introspection        bool
	ContractFingerprint  golem.SchemaDigest
	ReportInternalError  func(context.Context, error)
	ExecutableSchema     gqlgengraphql.ExecutableSchema
	EventLimits          events.Limits
	Observer             observe.Observer
	Provider             golem.Provider
	WebSocketInit        func(context.Context, json.RawMessage) (context.Context, error)
	SubscriptionRecheck  SubscriptionRecheck[P]
}

type SubscriptionRecheck[P any] struct {
	Interval time.Duration
	Check    func(context.Context, P, Operation) error
}

type Operation struct {
	Document   *ast.QueryDocument
	Definition *ast.OperationDefinition
	Variables  map[string]any
}

type Location struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

type Error struct {
	Message    string         `json:"message"`
	Locations  []Location     `json:"locations,omitempty"`
	Path       []any          `json:"path,omitempty"`
	Extensions map[string]any `json:"extensions"`
}
type Response struct {
	Data       any            `json:"data,omitempty"`
	Errors     []Error        `json:"errors,omitempty"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

type Executor[P any] interface {
	Execute(context.Context, P, Operation) Response
	ListBounds() ListBounds
}

// ClientManifestExecutor exposes the manifest format understood by an executor.
// Wrappers around a generated executor forward this capability with Execute.
// Executors without it retain the original manifest format.
type ClientManifestExecutor interface {
	ClientManifestVersion() int
}

type ClientCapabilitiesExecutor interface{ RequiredClientCapabilities() []string }

type serverExecutionConfig[P any] struct {
	PrincipalFromContext func(context.Context) (P, bool)
	ReportInternalError  func(context.Context, error)
	Observer             observe.Observer
	Provider             golem.Provider
	WebSocketInit        func(context.Context, json.RawMessage) (context.Context, error)
	SubscriptionRecheck  SubscriptionRecheck[P]
}

type Server[P any] struct {
	documentCheckPolicy
	dataIncarnation       golem.DataIncarnation
	clientManifestVersion int
	clientCapabilities    []string
	config                serverExecutionConfig[P]
	executor              Executor[P]
	concurrency           chan struct{}
	executable            gqlgengraphql.ExecutableSchema
	eventLimits           events.Limits
	lifecycle             context.Context
	cancel                context.CancelFunc
	connections           sync.WaitGroup
	rechecks              sync.WaitGroup
	lifecycleMu           sync.Mutex
	shuttingDown          bool
}

func NewServer[P any](sdl string, config Config[P], executor Executor[P]) (*Server[P], error) {
	if config.PrincipalFromContext == nil {
		return nil, fmt.Errorf("GraphQL PrincipalFromContext is required")
	}
	if config.ReportInternalError == nil {
		return nil, fmt.Errorf("GraphQL ReportInternalError is required")
	}
	if executor == nil {
		return nil, fmt.Errorf("GraphQL executor is required")
	}
	limits, err := NormalizeLimits(config.Limits)
	if err != nil {
		return nil, err
	}
	eventLimits, err := events.NormalizeLimits(config.EventLimits)
	if err != nil {
		return nil, err
	}
	if err := validateSubscriptionRecheck(config.SubscriptionRecheck); err != nil {
		return nil, err
	}
	policy, err := newDocumentCheckPolicy(DocumentCheckConfig{
		SDL: sdl, Limits: limits, ListBounds: executor.ListBounds(),
		Introspection: config.Introspection, ContractFingerprint: config.ContractFingerprint,
	})
	if err != nil {
		return nil, err
	}
	if config.ExecutableSchema != nil && config.ExecutableSchema.Schema() == nil {
		return nil, fmt.Errorf("GraphQL executable schema is incomplete")
	}
	manifestVersion := 1
	var capabilities []string
	if source, ok := executor.(ClientManifestExecutor); ok {
		manifestVersion = source.ClientManifestVersion()
	}
	if source, ok := executor.(ClientCapabilitiesExecutor); ok {
		capabilities = append([]string(nil), source.RequiredClientCapabilities()...)
	}
	if config.Bundle.FormatVersion() != 0 {
		compilation, err := policyschema.DecodeActive(config.Bundle)
		if err != nil {
			return nil, fmt.Errorf("GraphQL capability bundle: %w", err)
		}
		if config.Bundle.Contract().Fingerprint() != config.ContractFingerprint {
			return nil, fmt.Errorf("GraphQL capability bundle differs from the server contract fingerprint")
		}
		required := compilation.Contract.RequiredClientCapabilities()
		if source, ok := executor.(ClientCapabilitiesExecutor); ok && !slices.Equal(source.RequiredClientCapabilities(), required) {
			return nil, fmt.Errorf("GraphQL executor capabilities differ from the active bundle")
		}
		if source, ok := executor.(ClientManifestExecutor); ok && source.ClientManifestVersion() != compilation.Contract.RequiredClientManifestVersion() {
			return nil, fmt.Errorf("GraphQL executor manifest format differs from the active bundle")
		}
		manifestVersion, capabilities = compilation.Contract.RequiredClientManifestVersion(), append([]string(nil), required...)
	}
	var incarnation golem.DataIncarnation
	if source, ok := executor.(DataIncarnationExecutor); ok {
		incarnation = source.DataIncarnation()
	}
	incarnationRequired := slices.Contains(capabilities, dataincarnation.Capability)
	if incarnationRequired != incarnation.Valid() || incarnationRequired && config.Bundle.FormatVersion() == 0 {
		return nil, fmt.Errorf("GraphQL durable data identity requires the authoritative opted bundle and admitted executor source")
	}
	if incarnationRequired {
		if _, ok := executor.(PrincipalAuthenticationExecutor[P]); !ok {
			return nil, fmt.Errorf("GraphQL durable data identity requires principal authentication capability")
		}
	}
	lifecycle, cancel := context.WithCancel(context.Background())
	return &Server[P]{
		documentCheckPolicy: policy,
		dataIncarnation:     incarnation, clientManifestVersion: manifestVersion, clientCapabilities: capabilities,
		config: serverExecutionConfig[P]{
			PrincipalFromContext: config.PrincipalFromContext, ReportInternalError: config.ReportInternalError,
			Observer: config.Observer, Provider: config.Provider,
			WebSocketInit: config.WebSocketInit, SubscriptionRecheck: config.SubscriptionRecheck,
		},
		executor: executor, concurrency: make(chan struct{}, policy.limits.MaxResolverConcurrency),
		executable: config.ExecutableSchema, eventLimits: eventLimits, lifecycle: lifecycle, cancel: cancel,
	}, nil
}

func (server *Server[P]) SDL() string {
	if server == nil {
		return ""
	}
	return server.sdl
}
func (server *Server[P]) ContractFingerprint() golem.SchemaDigest {
	if server == nil {
		return golem.SchemaDigest{}
	}
	return server.contractFingerprint
}
func (server *Server[P]) Handler() http.Handler { return http.HandlerFunc(server.serveHTTP) }

type requestEnvelope struct {
	Query         string          `json:"query"`
	OperationName string          `json:"operationName"`
	Variables     json.RawMessage `json:"variables"`
	Extensions    json.RawMessage `json:"extensions,omitempty"`
}

type Request struct {
	Query         string
	OperationName string
	Variables     map[string]any
}

func (server *Server[P]) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	// Set this before parsing or authentication so refused discovery requests,
	// including malformed bodies and SSE attempts, cannot be cached either.
	if server.dataIncarnation.Valid() {
		writer.Header().Set("Cache-Control", "no-store")
	}
	if isWebSocketUpgrade(request) {
		server.serveWebSocket(writer, request)
		return
	}
	negotiated := negotiateEventStream(request.Header.Values("Accept"))
	if negotiated == eventStreamPreferred {
		server.serveSSE(writer, request)
		return
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	if request.Method != http.MethodPost {
		writer.WriteHeader(http.StatusMethodNotAllowed)
		writeResponse(writer, Response{Errors: []Error{publicError("METHOD_NOT_ALLOWED", "GraphQL requires POST")}})
		return
	}
	request.Body = http.MaxBytesReader(writer, request.Body, int64(server.limits.MaxRequestBytes))
	decoded, extensions, failure := decodeHTTPRequest(request.Body, server.limits)
	if failure != nil {
		writeResponse(writer, Response{Errors: []Error{*failure}})
		return
	}
	if extensions != nil && extensions.discoveryNonce != "" {
		writer.Header().Set("Cache-Control", "no-store")
	}
	principal, ok := server.config.PrincipalFromContext(request.Context())
	if !ok {
		writeResponse(writer, Response{Errors: []Error{publicError("UNAUTHENTICATED", "authentication is required")}})
		return
	}
	if extensions != nil && extensions.discoveryNonce != "" {
		if negotiated != eventStreamRefused {
			writeResponse(writer, Response{Errors: []Error{publicError("BAD_REQUEST", "data incarnation discovery requires the JSON transport")}})
			return
		}
		writeResponse(writer, server.discoverDataIncarnation(request.Context(), principal, extensions))
		return
	}
	if failure := server.handshakeFailure(extensions, false); failure != nil {
		writeResponse(writer, Response{Errors: []Error{*failure}})
		return
	}
	if negotiated == eventStreamAcceptable {
		prepared, failure := server.prepareRequest(decoded, true)
		if failure == nil && prepared.Operation.Definition.Operation == ast.Subscription {
			server.streamSSE(writer, request, principal, decoded, extensions, prepared, refuseJSON)
			return
		}
		if failure == nil {
			writeResponse(writer, server.execute(request.Context(), principal, decoded, true, &prepared))
			return
		}
	}
	writeResponse(writer, server.execute(request.Context(), principal, decoded, true, nil))
}

func decodeHTTPRequest(body io.Reader, limits Limits) (Request, *requestExtensions, *Error) {
	fail := func(failure Error) (Request, *requestExtensions, *Error) {
		return Request{}, nil, &failure
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	var envelope struct {
		Query         json.RawMessage `json:"query"`
		OperationName json.RawMessage `json:"operationName"`
		Variables     json.RawMessage `json:"variables"`
		Extensions    json.RawMessage `json:"extensions"`
	}
	if err := decoder.Decode(&envelope); err != nil {
		return fail(publicError("BAD_REQUEST", "invalid GraphQL request"))
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fail(publicError("BAD_REQUEST", "invalid GraphQL request"))
	}
	var extensions *requestExtensions
	if len(envelope.Extensions) != 0 && string(envelope.Extensions) != "null" {
		extensionDecoder := json.NewDecoder(bytes.NewReader(envelope.Extensions))
		extensionDecoder.DisallowUnknownFields()
		extensions = &requestExtensions{}
		if err := extensionDecoder.Decode(extensions); err != nil {
			return fail(publicError("BAD_REQUEST", "invalid GraphQL request"))
		}
	}
	if discovery, failure := decodeDiscovery(extensions); discovery {
		if failure != nil {
			return fail(*failure)
		}
		if len(envelope.Query) != 0 || len(envelope.OperationName) != 0 || len(envelope.Variables) != 0 {
			return fail(publicError("BAD_REQUEST", "discovery cannot include executable fields"))
		}
		return Request{}, extensions, nil
	}
	var query, operationName string
	if err := json.Unmarshal(envelope.Query, &query); err != nil || query == "" {
		return fail(publicError("BAD_REQUEST", "GraphQL request requires a query"))
	}
	if len(envelope.OperationName) != 0 {
		if err := json.Unmarshal(envelope.OperationName, &operationName); err != nil {
			return fail(publicError("BAD_REQUEST", "invalid GraphQL request"))
		}
	}
	if exceedsLexicalTokenLimit(query, limits.MaxTokens) {
		return fail(limitError(limitTokens, limits.MaxTokens, nil))
	}
	variables := map[string]any{}
	if len(envelope.Variables) != 0 && string(envelope.Variables) != "null" {
		if len(envelope.Variables) > limits.MaxVariableBytes {
			return fail(limitError(limitVariableBytes, limits.MaxVariableBytes, nil))
		}
		variableDecoder := json.NewDecoder(strings.NewReader(string(envelope.Variables)))
		variableDecoder.UseNumber()
		if err := variableDecoder.Decode(&variables); err != nil {
			return fail(publicError("BAD_USER_INPUT", "invalid GraphQL variables"))
		}
	}
	return Request{Query: query, OperationName: operationName, Variables: variables}, extensions, nil
}

// Execute applies the same parse, validation, coercion, limit, isolation, and
// panic boundary used by Handler without re-resolving an already trusted
// principal. It is the direct-execution surface used by tests and embedding.
// Response data holds decoded Go values, so object key order is not retained;
// Handler writes the same data in selection order.
func (server *Server[P]) Execute(ctx context.Context, principal P, request Request) (response Response) {
	return decodedResponse(server.execute(ctx, principal, request, false, nil))
}

// execute receives byteLimitsChecked=true after the raw
// request body and raw variables have already been bounded. Re-encoding those
// values can add canonical JSON envelope/escaping bytes and must not turn an
// accepted HTTP boundary into a second, representation-dependent refusal.
func (server *Server[P]) execute(ctx context.Context, principal P, request Request, byteLimitsChecked bool, admitted *preparedRequest) Response {
	return server.executeWithReadComplexity(ctx, principal, request, byteLimitsChecked, admitted, 0)
}

func (server *Server[P]) executeWithReadComplexity(ctx context.Context, principal P, request Request, byteLimitsChecked bool, admitted *preparedRequest, readComplexity int) (response Response) {
	if server == nil || ctx == nil {
		return Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "internal server error")}}
	}
	var operationSpan *observeexec.Span
	ctx, commits := commitreport.Install(ctx)
	ctx, operationSpan = observeexec.Begin(ctx, server.config.Observer, server.config.Provider, golem.ModelID{}, observe.KindGraphQL, observe.OperationGraphQLRequest, observe.PhaseFinish)
	defer func() {
		if recovered := recover(); recovered != nil {
			server.config.ReportInternalError(ctx, fmt.Errorf("GraphQL executor panic: %v\n%s", recovered, debug.Stack()))
			response = Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "internal server error")}}
		}
		if state, reported := commits.State(); reported && len(response.Errors) != 0 {
			mergeGolemExtensions(&response, map[string]any{"commit": state})
		}
		response = server.stampDataIncarnation(response)
		if operationSpan != nil {
			outcome, reason := graphQLObservationResult(response)
			observeexec.Finish(operationSpan, outcome, reason)
		}
	}()
	var preparedOperation preparedRequest
	if admitted != nil {
		preparedOperation = *admitted
	} else {
		policy := server.documentCheckPolicy
		if readComplexity != 0 {
			policy.limits.MaxComplexity = readComplexity
		}
		var failure *Response
		preparedOperation, failure = policy.prepareRequest(request, byteLimitsChecked)
		if failure != nil {
			return *failure
		}
	}
	if preparedOperation.Operation.Definition.Operation == ast.Subscription {
		return Response{Errors: []Error{publicError("SUBSCRIPTION_TRANSPORT_REQUIRED", "GraphQL subscriptions require graphql-transport-ws")}}
	}
	if server.executable == nil && preparedOperation.rootMeta {
		return Response{Errors: []Error{publicError("GRAPHQL_VALIDATION_FAILED", "__schema, __type and a root __typename need an executable schema, which this GraphQL server does not have")}}
	}
	operation := observe.OperationGraphQLQuery
	if preparedOperation.Operation.Definition.Operation == ast.Mutation {
		operation = observe.OperationGraphQLMutation
	}
	operationSpan.SetOperation(operation)
	if ctx.Err() != nil {
		return Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "request was cancelled")}}
	}
	select {
	case server.concurrency <- struct{}{}:
		defer func() { <-server.concurrency }()
	case <-ctx.Done():
		return Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "request was cancelled")}}
	}
	prepared := server.executor.Execute(ctx, principal, preparedOperation.Operation)
	return server.renderResponse(ctx, request, preparedOperation.Operation, prepared)
}

func graphQLObservationResult(response Response) (observe.Outcome, observe.Reason) {
	if len(response.Errors) == 0 {
		return observe.OutcomeSuccess, observe.ReasonNone
	}
	for _, failure := range response.Errors {
		code, _ := failure.Extensions["code"].(string)
		switch code {
		case "INTERNAL_SERVER_ERROR":
			return observe.OutcomeFailure, observe.ReasonProvider
		case "UNAUTHENTICATED", "FORBIDDEN":
			return observe.OutcomeRefused, observe.ReasonAuthorization
		case "NOT_FOUND":
			return observe.OutcomeRefused, observe.ReasonNotFound
		case "CONFLICT":
			return observe.OutcomeRefused, observe.ReasonConflict
		case "QUERY_LIMIT_EXCEEDED", "INPUT_LIMIT_EXCEEDED", string(golem.CodeLimitExceeded):
			return observe.OutcomeRefused, observe.ReasonLimit
		}
	}
	return observe.OutcomeRefused, observe.ReasonInvalidInput
}

type preparedRequest struct {
	Operation  Operation
	rootMeta   bool
	complexity *int
}

const (
	maxIntrospectionSchemaRoots = 1
	maxIntrospectionTypeRoots   = 8
)

func (server *Server[P]) prepareRequest(request Request, byteLimitsChecked bool) (preparedRequest, *Response) {
	return server.documentCheckPolicy.prepareRequest(request, byteLimitsChecked)
}

func (server *Server[P]) executePrepared(ctx context.Context, request Request, document *ast.QueryDocument, definition *ast.OperationDefinition, variables map[string]any, prepared Response) Response {
	ctx, err := withPreparedOperation(context.WithoutCancel(ctx), prepared)
	if err != nil {
		return Response{Errors: []Error{PresentError(ctx, err, nil, server.config.ReportInternalError)}}
	}
	recoverExecution := func(recoverCtx context.Context, recovered any) error {
		server.config.ReportInternalError(recoverCtx, fmt.Errorf("gqlgen executable panic: %v", recovered))
		return errors.New("internal GraphQL execution error")
	}
	opCtx := &gqlgengraphql.OperationContext{
		RawQuery: request.Query, Variables: variables, OperationName: request.OperationName,
		Doc: document, Operation: definition, DisableIntrospection: !server.introspection,
		RecoverFunc: recoverExecution,
		ResolverMiddleware: func(middlewareCtx context.Context, next gqlgengraphql.Resolver) (any, error) {
			return next(middlewareCtx)
		},
		RootResolverMiddleware: func(middlewareCtx context.Context, next gqlgengraphql.RootResolver) gqlgengraphql.Marshaler {
			return next(middlewareCtx)
		},
	}
	ctx = gqlgengraphql.WithOperationContext(ctx, opCtx)
	ctx = gqlgengraphql.WithResponseContext(ctx, gqlgengraphql.DefaultErrorPresenter, recoverExecution)
	handler := server.executable.Exec(ctx)
	if handler == nil {
		return Response{Errors: []Error{PresentError(ctx, errors.New("gqlgen executable returned no response handler"), nil, server.config.ReportInternalError)}}
	}
	result := handler(ctx)
	if result == nil {
		return Response{Errors: []Error{PresentError(ctx, errors.New("gqlgen executable returned no response"), nil, server.config.ReportInternalError)}}
	}
	response := Response{Errors: append([]Error(nil), prepared.Errors...)}
	preparedErrorPaths := make(map[string]struct{}, len(prepared.Errors))
	for _, failure := range prepared.Errors {
		if key, pathErr := preparedPathKey(failure.Path); pathErr == nil && len(failure.Path) != 0 {
			preparedErrorPaths[key] = struct{}{}
		}
	}
	for _, executableError := range result.Errors {
		path := make([]any, 0, len(executableError.Path))
		for _, element := range executableError.Path {
			switch value := element.(type) {
			case ast.PathName:
				path = append(path, string(value))
			case ast.PathIndex:
				path = append(path, int(value))
			}
		}
		if key, pathErr := preparedPathKey(path); pathErr == nil {
			if _, authoritative := preparedErrorPaths[key]; authoritative {
				continue
			}
		}
		response.Errors = append(response.Errors, PresentError(ctx, fmt.Errorf("gqlgen executable: %s", executableError.Message), path, server.config.ReportInternalError))
	}
	if len(result.Data) != 0 && !bytes.Equal(bytes.Trim(result.Data, " \t\r\n"), []byte("null")) {
		data, err := canonicalExecutableDataWithLimit(result.Data, server.limits.MaxResultBytes)
		if err != nil {
			return server.resultFailure(ctx, definition.Operation, response, err)
		}
		response.Data = data
	}
	return response
}

func publicError(code, message string) Error {
	return Error{Message: message, Extensions: map[string]any{"code": code}}
}

// PresentError maps Golem's transport-neutral public failures without exposing
// wrapped policy, SQL, driver, file, or stack details. Unknown failures are
// reported through the trusted callback and presented as INTERNAL_SERVER_ERROR.
func PresentError(ctx context.Context, err error, path []any, report func(context.Context, error)) Error {
	if response, rooted := compileerr.RootOf(err); rooted && path == nil {
		path = []any{response}
	}
	var compileFailure *compileerr.Error
	if errors.Is(err, pagecontract.ErrInvalidKeyset) || errors.As(err, &compileFailure) && errors.Is(compileFailure.Cause(), pagecontract.ErrInvalidKeyset) {
		return Error{Message: "The list continuation is invalid. Restart from the first page.", Path: append([]any(nil), path...), Extensions: map[string]any{"code": "CURSOR_INVALID"}}
	}
	if errors.Is(err, semanticruntime.ErrStaleGeneration) {
		return Error{Message: semanticruntime.StaleGenerationMessage, Path: append([]any(nil), path...), Extensions: map[string]any{"code": semanticruntime.StaleGenerationCode}}
	}
	// Re-entry is an application integration error even when a mutation
	// boundary wraps the cause in a generic client-input error.
	if errors.Is(err, providerhandle.ErrMutationWriterReentry) {
		return presentInternalError(ctx, err, path, report)
	}
	if errors.As(err, &compileFailure) && !compileFailure.Internal() {
		return presentCompileError(compileFailure, path)
	}
	var failure *golem.Error
	if errors.As(err, &failure) {
		if report != nil && failure.Code == golem.CodeLimitExceeded && failure.Limit == golem.LimitListItems {
			report(ctx, err)
		}
		mcpinput.Record(ctx, mcpinput.Detail{
			Code: string(failure.Code), Field: failure.InputField, Reason: string(failure.Reason),
			Message: failure.Message, Path: path,
		})
		return Error{Message: failure.Message, Path: append([]any(nil), path...), Extensions: publicErrorExtensions(failure)}
	}
	if code, ok := events.CodeOf(err); ok {
		presented := Error{Message: string(code), Path: append([]any(nil), path...), Extensions: map[string]any{"code": string(code)}}
		if reason, reasoned := events.ReasonOf(err); reasoned {
			presented.Extensions["reason"] = string(reason)
			var failure *events.Error
			if code != events.CodeSubscriptionResync && errors.As(err, &failure) && failure.Detail() != "" {
				presented.Message = string(code) + ": " + failure.Detail()
			}
		}
		if code == events.CodeSubscriptionResync {
			if _, present := presented.Extensions["reason"]; !present {
				presented.Extensions["reason"] = string(events.ReasonResyncRequired)
			}
			if events.RetainsSnapshot(err) {
				presented.Extensions["retainSnapshot"] = true
			}
		}
		return presented
	}
	return presentInternalError(ctx, err, path, report)
}

func presentInternalError(ctx context.Context, err error, path []any, report func(context.Context, error)) Error {
	if report != nil && err != nil {
		report(ctx, err)
	}
	result := publicError("INTERNAL_SERVER_ERROR", "internal server error")
	result.Path = append([]any(nil), path...)
	return result
}
func presentCompileError(failure *compileerr.Error, path []any) Error {
	extensions := map[string]any{"code": "BAD_USER_INPUT"}
	if reason := failure.Reason(); reason != "" {
		extensions["reason"] = string(reason)
	}
	if argument := failure.Argument(); argument != "" {
		extensions["argument"] = argument
	}
	if limit := failure.Limit(); limit != "" {
		extensions["limit"] = limit
	}
	if maximum, ok := failure.Max(); ok {
		extensions["max"] = maximum
	}
	if minimum, ok := failure.Min(); ok {
		extensions["min"] = minimum
	}
	if expected := failure.ExpectedType(); expected != "" {
		extensions["expectedType"] = expected
	}
	if allowed := failure.AllowedValues(); len(allowed) != 0 {
		extensions["allowedValues"] = allowed
	}
	if example := failure.Example(); example != "" {
		extensions["example"] = example
	}
	return Error{Message: failure.Message(), Path: append([]any(nil), path...), Extensions: extensions}
}

func publicErrorExtensions(failure *golem.Error) map[string]any {
	extensions := map[string]any{"code": string(failure.Code)}
	if failure.Reason != "" {
		extensions["reason"] = string(failure.Reason)
	}
	if failure.InputField != "" {
		extensions["field"] = failure.InputField
	}
	if failure.Limit != "" {
		extensions["limit"] = string(failure.Limit)
		extensions["max"] = failure.LimitMax
	}
	if failure.Code == golem.CodeCommittedResultUnavailable {
		extensions["committed"] = true
	}
	if failure.Unreadable != 0 {
		extensions["unreadable"] = failure.Unreadable
	}
	return extensions
}

func writeResponse(writer io.Writer, response Response) {
	buffer := responseBuffers.Get().(*bytes.Buffer)
	defer func() {
		if buffer.Cap() <= maxPooledResponseBuffer {
			buffer.Reset()
			responseBuffers.Put(buffer)
		}
	}()
	if err := encodeResponseInto(buffer, response); err != nil {
		return
	}
	buffer.WriteByte('\n')
	_, _ = writer.Write(buffer.Bytes())
}
func exceedsLexicalTokenLimit(query string, limit int) bool {
	scanner := lexer.New(&ast.Source{Name: "request.graphql", Input: query})
	count := 0
	for {
		token, err := scanner.ReadToken()
		if err != nil || token.Kind == lexer.EOF {
			return false
		}
		if token.Kind == lexer.Comment {
			continue
		}
		count++
		if count > limit {
			return true
		}
	}
}

func inputShape(value any, depth int) (nodes, maximumDepth, listItems, bytes int) {
	nodes, maximumDepth = 1, depth
	switch value := value.(type) {
	case string:
		bytes += len(value)
	case json.Number:
		bytes += len(value)
	case []any:
		listItems = len(value)
		for _, child := range value {
			childNodes, childDepth, childItems, childBytes := inputShape(child, depth+1)
			nodes += childNodes
			if childItems > listItems {
				listItems = childItems
			}
			bytes += childBytes
			if childDepth > maximumDepth {
				maximumDepth = childDepth
			}
		}
	case map[string]any:
		for key, child := range value {
			bytes += len(key)
			childNodes, childDepth, childItems, childBytes := inputShape(child, depth+1)
			nodes += childNodes
			if childItems > listItems {
				listItems = childItems
			}
			bytes += childBytes
			if childDepth > maximumDepth {
				maximumDepth = childDepth
			}
		}
	}
	return
}

type operationShapeStats struct {
	nodes, depth, fields, aliases int
	introspection, malformed      bool
	limit                         *limitBound
}

func boundedOperationShape(set ast.SelectionSet, fragments ast.FragmentDefinitionList, limits Limits) operationShapeStats {
	stats := operationShapeStats{}
	exceed := func(bound *limitBound) { stats.limit = bound }
	var walk func(ast.SelectionSet, int, map[string]bool, bool)
	walk = func(current ast.SelectionSet, depth int, stack map[string]bool, introspection bool) {
		if stats.limit != nil || stats.malformed {
			return
		}
		if !introspection && depth > stats.depth {
			stats.depth = depth
		}
		if stats.depth > limits.MaxDepth {
			exceed(limitDepth)
			return
		}
		for _, selection := range current {
			stats.nodes++
			if stats.nodes > limits.MaxASTNodes {
				exceed(limitASTNodes)
				return
			}
			switch value := selection.(type) {
			case *ast.Field:
				stats.fields++
				if value.Alias != "" && value.Alias != value.Name {
					stats.aliases++
				}
				if introspectionRoot(value) {
					stats.introspection = true
				}
				if stats.fields > limits.MaxSelectedFields {
					exceed(limitSelectedFields)
					return
				}
				if stats.aliases > limits.MaxAliases {
					exceed(limitAliases)
					return
				}
				walk(value.SelectionSet, depth+1, stack, introspection || introspectionRoot(value))
			case *ast.InlineFragment:
				walk(value.SelectionSet, depth, stack, introspection)
			case *ast.FragmentSpread:
				fragment := fragments.ForName(value.Name)
				if stack[value.Name] || fragment == nil {
					stats.malformed = true
					return
				}
				stack[value.Name] = true
				walk(fragment.SelectionSet, depth, stack, introspection)
				delete(stack, value.Name)
			default:
				stats.malformed = true
			}
			if stats.limit != nil || stats.malformed {
				return
			}
		}
	}
	walk(set, 1, map[string]bool{}, false)
	return stats
}

type rootMetaSelection struct {
	schemas, types map[string]bool
	typename       bool
}

func (meta *rootMetaSelection) collect(set ast.SelectionSet, fragments ast.FragmentDefinitionList, variables map[string]any, stack map[string]bool) error {
	for _, selection := range set {
		switch value := selection.(type) {
		case *ast.Field:
			if !graphqlIncluded(value.Directives, variables) {
				continue
			}
			responseName := value.Alias
			if responseName == "" {
				responseName = value.Name
			}
			switch value.Name {
			case "__schema":
				meta.schemas[responseName] = true
			case "__type":
				meta.types[responseName] = true
			case "__typename":
				meta.typename = true
			}
		case *ast.InlineFragment:
			if !graphqlIncluded(value.Directives, variables) {
				continue
			}
			if err := meta.collect(value.SelectionSet, fragments, variables, stack); err != nil {
				return err
			}
		case *ast.FragmentSpread:
			if !graphqlIncluded(value.Directives, variables) {
				continue
			}
			fragment := fragments.ForName(value.Name)
			if fragment == nil || stack[value.Name] {
				return fmt.Errorf("GraphQL fragment expansion is invalid")
			}
			stack[value.Name] = true
			err := meta.collect(fragment.SelectionSet, fragments, variables, stack)
			delete(stack, value.Name)
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("GraphQL selection kind is invalid")
		}
	}
	return nil
}

func introspectionRoot(field *ast.Field) bool {
	return field.Name == "__schema" || field.Name == "__type"
}

type astNodeBudget struct{ count, limit int }

func (budget *astNodeBudget) add() bool {
	budget.count++
	return budget.count > budget.limit
}

func documentASTNodesExceed(document *ast.QueryDocument, limit int) bool {
	budget := astNodeBudget{limit: limit}
	for _, operation := range document.Operations {
		if budget.add() || countVariableDefinitions(operation.VariableDefinitions, &budget) || countDirectives(operation.Directives, &budget) || countSelectionAST(operation.SelectionSet, &budget) {
			return true
		}
	}
	for _, fragment := range document.Fragments {
		if budget.add() || countVariableDefinitions(fragment.VariableDefinition, &budget) || countDirectives(fragment.Directives, &budget) || countSelectionAST(fragment.SelectionSet, &budget) {
			return true
		}
	}
	return false
}

func countVariableDefinitions(definitions ast.VariableDefinitionList, budget *astNodeBudget) bool {
	for _, definition := range definitions {
		if budget.add() || countTypeAST(definition.Type, budget) || countValueAST(definition.DefaultValue, budget) || countDirectives(definition.Directives, budget) {
			return true
		}
	}
	return false
}

func countTypeAST(value *ast.Type, budget *astNodeBudget) bool {
	if value == nil {
		return false
	}
	return budget.add() || countTypeAST(value.Elem, budget)
}

func countSelectionAST(set ast.SelectionSet, budget *astNodeBudget) bool {
	for _, selection := range set {
		if budget.add() {
			return true
		}
		switch value := selection.(type) {
		case *ast.Field:
			if countArguments(value.Arguments, budget) || countDirectives(value.Directives, budget) || countSelectionAST(value.SelectionSet, budget) {
				return true
			}
		case *ast.InlineFragment:
			if countDirectives(value.Directives, budget) || countSelectionAST(value.SelectionSet, budget) {
				return true
			}
		case *ast.FragmentSpread:
			if countDirectives(value.Directives, budget) {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func countDirectives(directives ast.DirectiveList, budget *astNodeBudget) bool {
	for _, directive := range directives {
		if budget.add() || countArguments(directive.Arguments, budget) {
			return true
		}
	}
	return false
}

func countArguments(arguments ast.ArgumentList, budget *astNodeBudget) bool {
	for _, argument := range arguments {
		if budget.add() || countValueAST(argument.Value, budget) {
			return true
		}
	}
	return false
}

func countValueAST(value *ast.Value, budget *astNodeBudget) bool {
	if value == nil {
		return false
	}
	if budget.add() {
		return true
	}
	for _, child := range value.Children {
		if budget.add() || countValueAST(child.Value, budget) {
			return true
		}
	}
	return false
}
