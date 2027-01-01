package pipeline

import (
	"strings"
	"testing"
)

func TestFreshGeneratedMCPDeclarationsStayOutOfPublicGraphQL(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(mcpVisibilitySchema, "§", "`")
	}, mcpVisibilityConsumer)
}

const mcpVisibilitySchema = `package app

import (
	"context"
	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{}

// Note is a message available to public GraphQL callers.
type Note struct {
	_ struct{} §golem:"model;id=visibility.Note;table=notes"§
	// ID identifies the message.
	ID int64 §db:"id" golem:"pk"§
}

// Board groups messages for public GraphQL callers.
type Board struct {
	_ struct{} §golem:"model;id=visibility.Board;table=boards"§
	// ID identifies the board.
	ID int64 §db:"id" golem:"pk"§
}

// Vault is a record accessed by approved private tools.
type Vault struct {
	_ struct{} §golem:"model;id=visibility.Vault;table=vaults"§
	// ID identifies the private record.
	ID int64 §db:"id" golem:"pk"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "mcp_visibility")
	golem.Actor[Actor](schema)
	golem.Model[Note](schema)
	golem.Model[Board](schema)
	golem.Model[Vault](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Note) DefinePolicy(rules *golem.Rules[Note], _ Actor) {
	rules.CanRead(golem.All[Note]())
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(
		golem.Expose[Note](golem.GraphQLOperations(golem.GraphQLFindMany), golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{Title: "Find a note", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})))),
		golem.Subscriptions[Note](),
	)
}

func (Board) DefinePolicy(rules *golem.Rules[Board], _ Actor) {
	rules.CanRead(golem.All[Board]())
}

func (Vault) DefinePolicy(rules *golem.Rules[Vault], _ Actor) {
	rules.CanRead(golem.All[Vault]())
}

func (Vault) GolemModel() golem.ModelSpec[Vault] {
	return golem.DefineModel(
		golem.Expose[Vault](golem.MCP(golem.MCPOperations(golem.MCPFindOne), golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{Title: "Find a vault", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})))),
		golem.Subscriptions[Vault](),
	)
}

// VaultReport is returned by the private reporting tool.
type VaultReport struct {
	// Entry identifies the private category in the report.
	Entry VaultReportEntry
}

// VaultReportEntry summarizes the private category.
type VaultReportEntry struct {
	// Label is the category label.
	Label string
}

type NoArgs struct{}

// InspectVault returns a report for the private tool caller.
func InspectVault(context.Context, *Caller[string], NoArgs) (VaultReport, error) {
	return VaultReport{Entry: VaultReportEntry{Label: "private"}}, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Output[VaultReport](operations, "VaultReport")
	golem.Output[VaultReportEntry](operations, "VaultReportEntry")
	golem.Query(operations, "inspectVault", InspectVault, golem.MCP(), golem.MCPMetadata(golem.MCPToolMetadata{Title: "Inspect vault", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false}))
}
`

const mcpVisibilityConsumer = `package acceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	gql "github.com/eleven-am/golem/go/graphql"
	"github.com/eleven-am/golem/go/provider/sqlite"
	"github.com/gorilla/websocket"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestMCPPublicVisibility(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil { t.Fatal(err) }
	defer db.Close()
	if _, err := db.UnsafeSQLX().ExecContext(ctx, "INSERT INTO notes (id) VALUES (7)"); err != nil { t.Fatal(err) }
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil { t.Fatal(err) }
	application, err := app.Open(ctx, app.Config[string]{
		Database: db, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(context.Context, string) (app.Actor, error) { return app.Actor{}, nil },
	})
	if err != nil { t.Fatal(err) }
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	server, err := application.GraphQL(app.GraphQLConfig[string]{
		Introspection: true,
		WebSocketInit: func(context.Context, json.RawMessage) (context.Context, error) { return deadline, nil },
		PrincipalFromContext: func(context.Context) (string, bool) { return "reader", true },
		ReportInternalError: func(_ context.Context, err error) { t.Errorf("internal: %v", err) },
	})
	if err != nil { t.Fatal(err) }
	defer server.Shutdown(context.Background())
	host := httptest.NewServer(server.Handler())
	defer host.Close()

	manifest, err := os.ReadFile("zz_golem_client.gen.ts")
	if err != nil { t.Fatal(err) }
	for _, name := range []string{"Vault", "vaultEvents", "inspectVault"} {
		if strings.Contains(server.SDL(), name) || strings.Contains(string(manifest), name) {
			t.Errorf("private name %s reached emitted SDL or manifest", name)
		}
	}
	publicQuery := "{ notes { items { id } } boards { items { id } } }"
	if body := visibilityHTTP(t, server.Handler(), publicQuery, "application/json"); !strings.Contains(body, "\"id\":\"7\"") || strings.Contains(body, "\"errors\"") {
		t.Fatalf("public control failed: %s", body)
	}
	for _, name := range []string{"Vault", "VaultReport", "VaultReportEntry"} {
		body := visibilityHTTP(t, server.Handler(), "{ __type(name: \""+name+"\") { name } }", "application/json")
		if !strings.Contains(body, "\"__type\":null") || strings.Contains(body, "\"errors\"") {
			t.Errorf("public introspection exposed or did not check %s: %s", name, body)
		}
	}

	bundle := app.GolemGeneratedSchemaBundle()
	checker, err := gql.NewGeneratedDocumentChecker(gql.GeneratedDocumentCheckConfig{Bundle: bundle})
	if err != nil { t.Fatal(err) }
	if result := checker.Check(gql.Request{Query: publicQuery}); !result.OK() {
		t.Fatalf("public document check failed: %+v", result)
	}
	var begins int
	var diagnostics []string
	executor, err := gql.NewGeneratedExecutor(gql.GeneratedExecutorConfig[string]{
		Bundle: bundle,
		BeginCaller: func(context.Context, string) (gql.CallerExecution, error) {
			begins++
			return nil, errors.New("unexpected caller")
		},
		ReportInternalError: func(_ context.Context, err error) { diagnostics = append(diagnostics, err.Error()) },
	})
	if err != nil { t.Fatal(err) }

	for _, operation := range []struct{ query, rawDiagnostic string }{
		{"query { alias: vault(where: { ID: \"7\" }) { id } }", "internal compile failure: query root \"vault\" is not generated"},
		{"query { alias: note(where: { ID: \"7\" }) { id } }", "internal compile failure: query root \"note\" is not generated"},
		{"query { ...PrivateFields } fragment PrivateFields on Query { alias: inspectVault { entry { label } } }", "internal compile failure: query root \"inspectVault\" is not generated"},
		{"query { notes { items { ...VaultFields } } } fragment VaultFields on Vault { id }", ""},
	} {
		query := operation.query
		if body := visibilityHTTP(t, server.Handler(), query, "application/json"); !strings.Contains(body, "GRAPHQL_VALIDATION_FAILED") {
			t.Errorf("public HTTP accepted %s: %s", query, body)
		}
		if result := checker.Check(gql.Request{Query: query}); result.OK() {
			t.Errorf("document checker accepted %s", query)
		}
		if operation.rawDiagnostic == "" { continue }
		document, err := parser.ParseQuery(&ast.Source{Input: query})
		if err != nil { t.Fatal(err) }
		diagnostics = nil
		reply := executor.Execute(ctx, "reader", gql.Operation{Document: document, Definition: document.Operations[0]})
		expected := []gql.Error{{
			Message: "internal server error",
			Path: []any{"alias"},
			Extensions: map[string]any{"code": "INTERNAL_SERVER_ERROR"},
		}}
		if begins != 0 || reply.Data != nil || !reflect.DeepEqual(reply.Errors, expected) ||
			!reflect.DeepEqual(diagnostics, []string{operation.rawDiagnostic}) {
			t.Fatalf("raw executor for %s: begins=%d, reply=%+v, diagnostics=%q", query, begins, reply, diagnostics)
		}
	}

	subscription := "subscription { alias: vaultEvents { id } }"
	if body := visibilityHTTP(t, server.Handler(), subscription, "text/event-stream"); !strings.Contains(body, "GRAPHQL_VALIDATION_FAILED") {
		t.Errorf("SSE accepted private subscription: %s", body)
	}
	dialer := websocket.Dialer{Subprotocols: []string{"graphql-transport-ws"}, HandshakeTimeout: 5*time.Second}
	conn, _, err := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(host.URL, "http"), nil)
	if err != nil { t.Fatal(err) }
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5*time.Second))
	if err := conn.WriteJSON(map[string]any{"type":"connection_init","payload":map[string]any{"golem":map[string]any{"protocol":1,"contract":server.ContractFingerprint().String(),"manifestVersion":3}}}); err != nil { t.Fatal(err) }
	var frame struct {
		Type string
		ID string
		Payload json.RawMessage
	}
	if err := conn.ReadJSON(&frame); err != nil || frame.Type != "connection_ack" { t.Fatalf("WS init: %+v, %v", frame, err) }
	if err := conn.WriteJSON(map[string]any{"type":"subscribe","id":"private","payload":map[string]string{"query":subscription}}); err != nil { t.Fatal(err) }
	if err := conn.ReadJSON(&frame); err != nil || frame.ID != "private" || frame.Type != "error" || !strings.Contains(string(frame.Payload), "GRAPHQL_VALIDATION_FAILED") {
		t.Fatalf("WS private subscription: %+v, %v", frame, err)
	}
}

func visibilityHTTP(t *testing.T, handler http.Handler, query, accept string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"query":query})
	if err != nil { t.Fatal(err) }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	body, err := io.ReadAll(recorder.Result().Body)
	if err != nil { t.Fatal(err) }
	return string(body)
}
`
