package pipeline

import (
	"strings"
	"testing"
)

func TestGeneratedMCPTodoCRUDWithConsentAndFixedProjection(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(mcpTodoSchema, "§", "`")
	}, mcpTodoConsumer)
}

const mcpTodoSchema = `package app

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{ Principal string }

// Todo is a task owned by one caller.
type Todo struct {
	_ struct{} §golem:"model;id=mcptodo.Todo;table=todos"§
	// ID is the stable task identifier and page key.
	ID string §db:"id" golem:"pk"§
	// Title describes the task.
	Title string §db:"title"§
	// Owner identifies the person allowed to access the task.
	Owner string §db:"owner" golem:"immutable"§
	// PrivateNote stores an optional note outside the tool projection.
	PrivateNote *string §db:"private_note"§
}

// Grant authorizes one principal to run one tool with exact arguments.
type Grant struct {
	_ struct{} §golem:"model;id=mcptodo.Grant;table=todo_grants"§
	// ID is the application-issued idempotency key.
	ID string §db:"id" golem:"pk"§
	// Principal identifies the authorized caller.
	Principal string §db:"principal"§
	// Tool is the fixed operation this grant permits.
	Tool string §db:"tool"§
	// Arguments are the approved normalized tool arguments.
	Arguments string §db:"arguments"§
	// State tracks the reservation and durable receipt.
	State string §db:"state"§
	// Binding records the fixed operation and catalog used by a durable receipt.
	Binding string §db:"binding"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "mcp_todo_acceptance")
	golem.Actor[Actor](schema)
	golem.Model[Todo](schema)
	golem.Model[Grant](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Todo) DefinePolicy(rules *golem.Rules[Todo], actor Actor) {
	own := Todos.Owner.Eq(actor.Principal)
	rules.CanRead(own)
	rules.CanCreate(own)
	rules.CanUpdate(own)
	rules.CanDelete(own)
}

func (Todo) GolemModel() golem.ModelSpec[Todo] {
	return golem.DefineModel(golem.Expose[Todo](
		golem.GraphQLOperations(golem.GraphQLFindMany),
		golem.GraphQLHookOwned(Todos.Owner),
		golem.MCP(
			golem.MCPOperations(golem.MCPFindOne, golem.MCPFindMany, golem.MCPCreate, golem.MCPUpdate),
			golem.MCPSelect(Todos.ID, Todos.Title),
			golem.MCPInput(Todos.ID, Todos.Title),
			golem.MCPConfigure(golem.MCPFindOne, golem.MCPMetadata(golem.MCPToolMetadata{Title: "Get a todo", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})),
			golem.MCPConfigure(golem.MCPFindMany, golem.MCPMetadata(golem.MCPToolMetadata{Title: "List todos", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false})),
			golem.MCPConfigure(golem.MCPCreate, golem.MCPMetadata(golem.MCPToolMetadata{Title: "Create a todo", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: false})),
			golem.MCPConfigure(golem.MCPUpdate, golem.MCPInput(Todos.Title), golem.MCPMetadata(golem.MCPToolMetadata{Title: "Update a todo", ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: false})),
		),
	))
}

func (Todo) BeforeCreate(ctx context.Context, request *TodoCreateRequest) error {
	return golem.SetCreate(request, Todos.Owner, golem.ActorFrom[Actor](ctx).Principal)
}

func (Grant) DefinePolicy(rules *golem.Rules[Grant], _ Actor) {
	rules.CannotRead(golem.All[Grant]())
}

func (Grant) GolemModel() golem.ModelSpec[Grant] {
	return golem.DefineModel(golem.GraphQL[Grant](golem.GraphQLHidden()))
}
`

const mcpTodoConsumer = `package acceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	gql "github.com/eleven-am/golem/go/graphql"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestTodoCRUD(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil {
		t.Fatal(err)
	}
	application, err := app.Open(ctx, app.Config[string]{
		Database: db, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(_ context.Context, principal string) (app.Actor, error) {
			return app.Actor{Principal: principal}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.UnsafeSQLX().ExecContext(ctx,
		"INSERT INTO todos (id, title, owner, private_note) VALUES ('b', 'second', 'alice', 'hidden'), ('c', 'third', 'alice', 'hidden'), ('x', 'another owner', 'carol', 'hidden')")
	if err != nil {
		t.Fatal(err)
	}

	lookup := func(ctx context.Context, tx *app.CallerTx[string], key string) (golem.Row[app.Grant], error) {
		return app.SystemEscape(tx).Grants.FindUnique(ctx, app.Grants.ByID.Value(key))
	}
	config := gql.Config[string]{ReportInternalError: func(_ context.Context, err error) { t.Log(err) }}
	backend, err := application.MCP(config, gql.MCPWriteHooks[string, *app.CallerTx[string]]{
		Claim: func(ctx context.Context, principal string, tx *app.CallerTx[string], attempt gql.MCPWriteAttempt) (gql.MCPWriteClaim, error) {
			denied := gql.MCPWriteClaim{State: gql.MCPWriteDenied}
			row, err := lookup(ctx, tx, attempt.IdempotencyKey)
			if errors.Is(err, golem.CodeNotFound) {
				return denied, nil
			}
			if err != nil {
				return gql.MCPWriteClaim{}, err
			}
			owner, _ := golem.Value(row, app.Grants.Principal).Get()
			tool, _ := golem.Value(row, app.Grants.Tool).Get()
			arguments, _ := golem.Value(row, app.Grants.Arguments).Get()
			state, _ := golem.Value(row, app.Grants.State).Get()
			binding, _ := golem.Value(row, app.Grants.Binding).Get()
			if owner != principal || tool != attempt.Tool || arguments != string(attempt.Arguments) ||
				attempt.OperationDigest == "" || attempt.CatalogDigest == "" {
				return denied, nil
			}
			receipt := "todo-grant/" + attempt.IdempotencyKey
			digest := attempt.CatalogDigest + "/" + attempt.OperationDigest
			if state == "recorded" && binding == digest {
				return gql.MCPWriteClaim{State: gql.MCPWriteCommitted, Receipt: receipt}, nil
			}
			if state != "approved" {
				return denied, nil
			}
			_, err = app.SystemEscape(tx).Grants.Update(ctx, app.Grants.ByID.Value(attempt.IdempotencyKey),
				app.Grants.Update(app.Grants.State.Set("reserved"), app.Grants.Binding.Set(digest)))
			return gql.MCPWriteClaim{Execute: true, Receipt: receipt}, err
		},
		Record: func(ctx context.Context, _ string, tx *app.CallerTx[string], attempt gql.MCPWriteAttempt, receipt string) error {
			row, err := lookup(ctx, tx, attempt.IdempotencyKey)
			if err != nil {
				return err
			}
			state, _ := golem.Value(row, app.Grants.State).Get()
			if state != "reserved" || receipt != "todo-grant/"+attempt.IdempotencyKey {
				return errors.New("receipt lacked reservation")
			}
			_, err = app.SystemEscape(tx).Grants.Update(ctx, app.Grants.ByID.Value(attempt.IdempotencyKey),
				app.Grants.Update(app.Grants.State.Set("recorded")))
			return err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	public, err := application.GraphQL(app.GraphQLConfig[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "alice", true },
		ReportInternalError:  config.ReportInternalError,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer public.Shutdown(context.Background())
	sdl := public.SDL()
	if !strings.Contains(sdl, "todos(") {
		t.Fatal("public GraphQL lost the list operation")
	}
	for _, private := range []string{"todo(", "createTodo(", "updateTodo(", "deleteTodo(", "type Grant"} {
		if strings.Contains(sdl, private) {
			t.Fatalf("public GraphQL exposes %s", private)
		}
	}
	var catalog struct {
		Tools []struct{ Name string }
	}
	if err := json.Unmarshal(backend.MCPCatalog(), &catalog); err != nil {
		t.Fatal(err)
	}
	toolNames := make([]string, 0, len(catalog.Tools))
	for _, tool := range catalog.Tools {
		toolNames = append(toolNames, tool.Name)
	}
	sort.Strings(toolNames)
	wantTools := []string{"create_todo", "get_todo", "list_todos", "update_todo"}
	if !reflect.DeepEqual(toolNames, wantTools) {
		t.Fatalf("catalog tool names=%v, want %v", toolNames, wantTools)
	}

	where := func(id string) map[string]any { return map[string]any{"ID": id} }
	create := map[string]any{"data": map[string]any{"id": "a", "title": "first"}}
	update := map[string]any{"where": where("a"), "data": map[string]any{"title": map[string]any{"set": "changed"}}}
	mutation := func(principal, tool, key string, args map[string]any, allowed bool) gql.MCPWriteResult {
		t.Helper()
		encoded, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.UnsafeSQLX().ExecContext(ctx,
			"INSERT INTO todo_grants (id, principal, tool, arguments, state, binding) VALUES (?, ?, ?, ?, 'approved', '')",
			key, principal, tool, string(encoded))
		if err != nil {
			t.Fatal(err)
		}
		result := backend.ExecuteMCPWrite(ctx, principal, tool, key, args)
		var state string
		if err := db.UnsafeSQLX().GetContext(ctx, &state, "SELECT state FROM todo_grants WHERE id = ?", key); err != nil {
			t.Fatal(err)
		}
		if allowed {
			if result.State != gql.MCPWriteCommitted || result.Receipt != "todo-grant/"+key || len(result.Response.Errors) != 0 || state != "recorded" {
				t.Fatalf("%s allowed: result=%+v grant=%s", tool, result, state)
			}
		} else if result.State != gql.MCPWriteDenied || result.Receipt != "" || len(result.Response.Errors) == 0 || state != "approved" {
			t.Fatalf("%s denied: result=%+v grant=%s", tool, result, state)
		}
		return result
	}
	read := func(principal, id string) gql.Response {
		return backend.ExecuteMCPTool(ctx, principal, "get_todo", map[string]any{"where": where(id)})
	}
	assertRow := func(response gql.Response, root, id, title string) {
		t.Helper()
		data, _ := response.Data.(map[string]any)
		want := map[string]any{"id": id, "title": title}
		if len(response.Errors) != 0 || !reflect.DeepEqual(data[root], want) {
			t.Fatalf("%s fixed row = %+v, want %v", root, response, want)
		}
	}
	assertHidden := func(response gql.Response) {
		t.Helper()
		data, _ := response.Data.(map[string]any)
		if data["todo"] != nil {
			t.Fatalf("private todo visible: %+v", response)
		}
	}
	if result := backend.ExecuteMCPWrite(ctx, "alice", "create_todo", "no-grant", create); result.State != gql.MCPWriteDenied || result.Receipt != "" {
		t.Fatalf("unapproved create: %+v", result)
	}
	spoof := map[string]any{"data": map[string]any{"id": "a", "title": "first", "owner": "alice"}}
	mutation("bob", "create_todo", "spoof-owner", spoof, false)
	assertHidden(read("alice", "a"))
	result := mutation("alice", "create_todo", "create", create, true)
	assertRow(result.Response, "createTodo", "a", "first")
	assertRow(read("alice", "a"), "todo", "a", "first")
	assertHidden(read("bob", "a"))
	var owner string
	if err := db.UnsafeSQLX().GetContext(ctx, &owner, "SELECT owner FROM todos WHERE id = 'a'"); err != nil || owner != "alice" {
		t.Fatalf("create did not derive owner from the caller: owner=%q, err=%v", owner, err)
	}

	type page struct {
		Rows []map[string]any
		Next *string
	}
	list := func(principal string, next *string) page {
		t.Helper()
		args := map[string]any{"take": 2}
		if next != nil {
			args["cursor"] = *next
		}
		response := backend.ExecuteMCPTool(ctx, principal, "list_todos", args)
		body, err := json.Marshal(response.Data)
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct{ Todos page }
		if len(response.Errors) != 0 || json.Unmarshal(body, &decoded) != nil || decoded.Todos.Rows == nil {
			t.Fatalf("list page: %+v", response)
		}
		return decoded.Todos
	}
	first := list("alice", nil)
	want := []map[string]any{{"id": "a", "title": "first"}, {"id": "b", "title": "second"}}
	if !reflect.DeepEqual(first.Rows, want) || first.Next == nil {
		t.Fatalf("first page: %+v", first)
	}
	second := list("alice", first.Next)
	want = []map[string]any{{"id": "c", "title": "third"}}
	if !reflect.DeepEqual(second.Rows, want) || second.Next != nil {
		t.Fatalf("second page: %+v", second)
	}
	blocked := list("bob", nil)
	if len(blocked.Rows) != 0 || blocked.Next != nil {
		t.Fatalf("unauthorized list revealed rows: %+v", blocked)
	}

	mutation("bob", "update_todo", "denied-update", update, false)
	assertRow(read("alice", "a"), "todo", "a", "first")
	result = mutation("alice", "update_todo", "update", update, true)
	assertRow(result.Response, "updateTodo", "a", "changed")
	remove := map[string]any{"where": where("a")}
	mutation("alice", "delete_todo", "unexposed-delete", remove, false)
	other, err := application.ForPrincipal(ctx, "bob")
	if err != nil { t.Fatal(err) }
	if _, err := other.Todos.Delete(ctx, app.Todos.ByID.Value("a")); err == nil {
		t.Fatal("scoped caller deleted another owner's Todo")
	}
	assertRow(read("alice", "a"), "todo", "a", "changed")
	caller, err := application.ForPrincipal(ctx, "alice")
	if err != nil { t.Fatal(err) }
	if _, err := caller.Todos.Delete(ctx, app.Todos.ByID.Value("a")); err != nil {
		t.Fatalf("delete through the application's caller API: %v", err)
	}
	assertHidden(read("alice", "a"))
	var count int
	if err := db.UnsafeSQLX().GetContext(ctx, &count, "SELECT count(*) FROM todos WHERE id = 'a'"); err != nil || count != 0 {
		t.Fatalf("deleted Todo remains: count=%d err=%v", count, err)
	}
}
`
