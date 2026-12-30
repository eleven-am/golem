package pipeline

import (
	"strings"
	"testing"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestGeneratedMCPReadUsesPrivateBindingsAndFieldPolicies(t *testing.T) {
	runGeneratedDTOConsumerArtifacts(t, "objecttypes", func(string) string {
		source := strings.ReplaceAll(mcpVisibilitySchema, "§", "`")
		source = strings.Replace(source, "func DefineSchema(schema *golem.Schema) {", "func DefineSchema(schema *golem.Schema) {\n\tgolem.WithDataIncarnation(schema)", 1)
		source = strings.Replace(source, "type Actor struct{}", "type Actor struct{ RowDenied, FieldDenied bool }", 1)
		source += "\ntype EnterResolver struct{}\ntype InternalFailure struct{}\n"
		source = strings.Replace(source, "// ID identifies the private record.\n\tID int64 `db:\"id\" golem:\"pk\"`",
			"// ID identifies the private record.\n\tID int64 `db:\"id\" golem:\"pk\"`\n\t// Secret identifies the private note protected by a field policy.\n\tSecret *string `db:\"secret\"`", 1)
		source = strings.Replace(source, "func (Vault) DefinePolicy(rules *golem.Rules[Vault], _ Actor) {\n\trules.CanRead(golem.All[Vault]())",
			"func (Vault) DefinePolicy(rules *golem.Rules[Vault], actor Actor) {\n\trules.CanRead(golem.All[Vault]())\n\tif actor.FieldDenied { rules.CannotReadFields(golem.All[Vault](), Vaults.Secret) }\n\tif actor.RowDenied { rules.CannotRead(Vaults.ID.Eq(int64(9))) }", 1)
		source = strings.Replace(source, "func (Board) DefinePolicy(rules *golem.Rules[Board], _ Actor) {\n\trules.CanRead(golem.All[Board]())",
			"func (Board) DefinePolicy(rules *golem.Rules[Board], actor Actor) {\n\trules.CanRead(golem.All[Board]())\n\tif actor.RowDenied { rules.CannotRead(Boards.ID.Eq(int64(2))) }", 1)
		source += `
type BoardScoresArgs struct {
	False golem.InputValue[bool]
	Zero int32
	Null golem.InputValue[string]
	Omitted golem.InputValue[string]
	ID golem.UUID
	Payload golem.JSON[any]
}

// Scores returns flags that let the client verify the fixed argument bindings.
func (Board) Scores(_ context.Context, _ golem.Row[Board], args BoardScoresArgs) ([][]string, error) {
	falseValue, falseSet := args.False.Get()
	if falseSet && !falseValue && args.Zero == 0 && args.Null.IsNull() && !args.Omitted.IsSet() &&
		args.ID.String() == "de305d54-75b4-431b-adb2-eb6b9e546014" &&
		string(args.Payload.Bytes()) == "{\"large\":9223372036854775808123,\"precise\":10000000000000001e-16}" {
		return [][]string{{"fixed arguments"}}, nil
	}
	return [][]string{{"incorrect arguments"}}, nil
}

func (Board) DefineGraphQL(model *golem.GraphQLModel[Board]) {
	golem.ComputedField(model, "scores", golem.GraphQLList(golem.GraphQLList(golem.GraphQLString().NonNull(), 3).NonNull(), 5).NonNull(), Board{}.Scores)
}

func (Board) GolemModel() golem.ModelSpec[Board] {
	return golem.DefineModel(golem.Expose[Board](
		golem.GraphQLOperations(golem.GraphQLFindMany),
		golem.MCP(
			golem.MCPConfigure(golem.MCPFindMany, golem.MCPMetadata(golem.MCPToolMetadata{
				Title: "List boards", ReadOnlyHint: true, DestructiveHint: false,
				IdempotentHint: true, OpenWorldHint: false,
			})),
			golem.MCPSelect(Boards.All(), golem.MCPComputedField[Board, BoardScoresArgs]("scores").Select(BoardScoresArgs{
				False: golem.InputValueOf(false), Zero: 0, Null: golem.NullInputValue[string](),
				ID: golem.MCPScalar[golem.UUID]("de305d54-75b4-431b-adb2-eb6b9e546014"),
				Payload: golem.MCPScalar[golem.JSON[any]]("{\"large\":9223372036854775808123,\"precise\":1.0000000000000001}"),
			})),
		),
	))
}
`
		source = strings.Replace(source, "func InspectVault(context.Context, *Caller[string], NoArgs) (VaultReport, error) {",
			"func InspectVault(ctx context.Context, _ *Caller[string], _ NoArgs) (VaultReport, error) {\n"+
				"\tif entered, ok := ctx.Value(EnterResolver{}).(chan struct{}); ok { close(entered); <-ctx.Done(); return VaultReport{}, ctx.Err() }\n"+
				"\tif err, ok := ctx.Value(InternalFailure{}).(error); ok { return VaultReport{}, err }", 1)
		return source
	}, strings.Replace(strings.Replace(mcpVisibilityConsumer, "func TestMCPPublicVisibility", "func assertMCPPublicVisibility", 1),
		"\"encoding/json\"", "\"encoding/json\"\n\tgoast \"go/ast\"\n\tgoparser \"go/parser\"\n\t\"go/token\"\n\t\"strconv\"", 1)+mcpReadConsumer,
		generatedDTOExecution{appFixtureSource: mcpReadFixtureSource}, compilerir.SQLite)
}

const mcpReadFixtureSource = `package app

import gql "github.com/eleven-am/golem/go/graphql"

func PrivateReadGraphQL[P any](application *App[P], config gql.Config[P]) (*gql.Server[P], error) {
	return application.golemGeneratedMCPPrivateServer(config)
}
`

const mcpReadConsumer = `
func mcpFixedRequest(t *testing.T, name string) gql.Request {
	t.Helper()
	file, err := goparser.ParseFile(token.NewFileSet(), "zz_golem_mcp.gen.go", nil, 0)
	if err != nil { t.Fatal(err) }
	var request gql.Request
	goast.Inspect(file, func(node goast.Node) bool {
		literal, ok := node.(*goast.CompositeLit)
		if !ok { return true }
		fields := make(map[string]string)
		for _, element := range literal.Elts {
			pair, ok := element.(*goast.KeyValueExpr)
			if !ok { continue }
			key, keyOK := pair.Key.(*goast.Ident)
			value, valueOK := pair.Value.(*goast.BasicLit)
			if keyOK && valueOK && value.Kind == token.STRING {
				fields[key.Name], _ = strconv.Unquote(value.Value)
			}
		}
		if fields["Name"] == name && fields["Document"] != "" {
			if request.Query != "" { t.Fatalf("duplicate fixed document for %s", name) }
			request = gql.Request{Query: fields["Document"], OperationName: fields["OperationName"]}
		}
		return true
	})
	if request.Query == "" || request.OperationName == "" { t.Fatalf("no fixed document for %s", name) }
	return request
}

func TestMCPGeneratedPrivateRead(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil { t.Fatal(err) }
	defer db.Close()
	if _, err := db.UnsafeSQLX().ExecContext(ctx, "INSERT INTO vaults (id, secret) VALUES (9, 'protected')"); err != nil { t.Fatal(err) }
	if _, err := db.UnsafeSQLX().ExecContext(ctx, "INSERT INTO boards (id) VALUES (1), (2), (3), (4), (5)"); err != nil { t.Fatal(err) }
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil { t.Fatal(err) }
	application, err := app.Open(ctx, app.Config[string]{
		Database: db, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(_ context.Context, principal string) (app.Actor, error) {
			return app.Actor{RowDenied: principal == "row-denied", FieldDenied: principal == "field-denied"}, nil
		},
	})
	if err != nil { t.Fatal(err) }
	if !application.DataIncarnation().Valid() { t.Fatal("MCP fixture has no admitted data identity") }
	var diagnostics []string
	config := gql.Config[string]{
		ReportInternalError: func(_ context.Context, err error) { diagnostics = append(diagnostics, err.Error()) },
	}
	backend, err := application.MCP(config)
	if err != nil { t.Fatal(err) }
	graph, err := app.PrivateReadGraphQL(application, config)
	if err != nil { t.Fatal(err) }
	if !strings.Contains(string(backend.MCPCatalog()), "\"get_vault\"") {
		t.Fatal("embedded catalog does not list the private read")
	}
	public, err := application.GraphQL(app.GraphQLConfig[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "reader", true },
		ReportInternalError: config.ReportInternalError,
	})
	if err != nil { t.Fatal(err) }
	defer public.Shutdown(context.Background())
	manifest, err := os.ReadFile("zz_golem_client.gen.ts")
	if err != nil { t.Fatal(err) }
	if strings.Contains(public.SDL(), "Vault") || strings.Contains(string(manifest), "Vault") ||
		!strings.Contains(public.SDL(), "boards(") || !strings.Contains(string(manifest), "boards") {
		t.Fatal("public SDL or client manifest has the wrong private/public inventory")
	}

	compare := func(ctx context.Context, principal, tool string, request gql.Request) gql.Response {
		t.Helper()
		got := backend.ExecuteMCPTool(ctx, principal, tool, request.Variables)
		want := graph.Execute(ctx, principal, request)
		if !reflect.DeepEqual(got.Data, want.Data) || !reflect.DeepEqual(got.Errors, want.Errors) {
			t.Fatalf("%s (%s): MCP data=%#v errors=%+v; GraphQL data=%#v errors=%+v", tool, principal, got.Data, got.Errors, want.Data, want.Errors)
		}
		return got
	}
	variables := map[string]any{"where": map[string]any{"ID": "9"}}
	read := mcpFixedRequest(t, "get_vault")
	read.Variables = variables
	got := compare(ctx, "reader", "get_vault", read)
	want := map[string]any{"vault": map[string]any{"_version": "0", "id": "9", "secret": "protected"}}
	if len(got.Errors) != 0 || !reflect.DeepEqual(got.Data, want) {
		t.Fatalf("private authorized read: %+v", got)
	}
	withheld := map[string]any{"vault": nil}
	got = compare(ctx, "field-denied", "get_vault", read)
	fieldError := gql.Error{Message: "field is not readable in this position", Path: []any{"vault"},
		Extensions: map[string]any{"code": "FORBIDDEN", "reason": "FIELD_NOT_READABLE"}}
	if !reflect.DeepEqual(got.Data, withheld) || !reflect.DeepEqual(got.Errors, []gql.Error{fieldError}) {
		t.Fatalf("private field policy: %+v", got)
	}
	got = compare(ctx, "row-denied", "get_vault", read)
	if len(got.Errors) != 0 || !reflect.DeepEqual(got.Data, withheld) {
		t.Fatalf("private row policy: %+v", got)
	}
	custom := mcpFixedRequest(t, "inspect_vault")
	got = compare(ctx, "reader", "inspect_vault", custom)
	want = map[string]any{"inspectVault": map[string]any{"entry": map[string]any{"label": "private"}}}
	if len(got.Errors) != 0 || !reflect.DeepEqual(got.Data, want) {
		t.Fatalf("private custom read: %+v", got)
	}
	bad := read
	bad.Variables = map[string]any{"where": map[string]any{"ID": false}}
	got = compare(ctx, "reader", "get_vault", bad)
	if got.Data != nil || len(got.Errors) != 1 || got.Errors[0].Extensions["code"] != "BAD_USER_INPUT" {
		t.Fatalf("malformed variable was not refused: %+v", got)
	}
	expired, cancelExpired := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelExpired()
	got = compare(expired, "reader", "get_vault", read)
	expiredError := gql.Error{Message: "request was cancelled", Extensions: map[string]any{"code": "INTERNAL_SERVER_ERROR"}}
	if got.Data != nil || !reflect.DeepEqual(got.Errors, []gql.Error{expiredError}) {
		t.Fatalf("expired request was not refused: %+v", got)
	}

	cancelActive := func(execute func(context.Context) gql.Response) gql.Response {
		t.Helper()
		entered := make(chan struct{})
		pending, cancel := context.WithTimeout(context.WithValue(ctx, app.EnterResolver{}, entered), 5*time.Second)
		defer cancel()
		finished := make(chan gql.Response, 1)
		go func() { finished <- execute(pending) }()
		select {
		case <-entered:
			cancel()
		case early := <-finished:
			t.Fatalf("operation returned before the resolver began: %+v", early)
		case <-pending.Done():
			t.Fatal("resolver never began")
		}
		select {
		case response := <-finished:
			return response
		case <-time.After(5*time.Second):
			t.Fatal("resolver did not stop after cancellation")
			return gql.Response{}
		}
	}
	got = cancelActive(func(ctx context.Context) gql.Response { return backend.ExecuteMCPTool(ctx, "reader", "inspect_vault", nil) })
	wantCancelled := cancelActive(func(ctx context.Context) gql.Response { return graph.Execute(ctx, "reader", custom) })
	if !reflect.DeepEqual(got.Data, wantCancelled.Data) || !reflect.DeepEqual(got.Errors, wantCancelled.Errors) || len(got.Errors) != 1 {
		t.Fatalf("cancellation mismatch: MCP=%+v GraphQL=%+v", got, wantCancelled)
	}

	diagnostics = nil
	privateFailure := "private diagnostic marker"
	errorContext := context.WithValue(ctx, app.InternalFailure{}, errors.New(privateFailure))
	got = backend.ExecuteMCPTool(errorContext, "reader", "inspect_vault", nil)
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], privateFailure) {
		t.Fatalf("internal diagnostic was not reported exactly once: %q", diagnostics)
	}
	if len(got.Errors) != 1 || got.Errors[0].Extensions["code"] != "INTERNAL_SERVER_ERROR" ||
		!reflect.DeepEqual(got.Errors[0].Path, []any{"inspectVault"}) || strings.Contains(got.Errors[0].Message, privateFailure) {
		t.Fatalf("internal error leaked details or lost classification: %+v", got)
	}
	graphFailure := graph.Execute(errorContext, "reader", custom)
	if !reflect.DeepEqual(got.Data, graphFailure.Data) || !reflect.DeepEqual(got.Errors, graphFailure.Errors) {
		t.Fatalf("internal error mismatch: MCP=%+v GraphQL=%+v", got, graphFailure)
	}

	type boardPage struct {
		Rows []struct { ID string; Scores [][]string }
		Next *string
	}
	parsePage := func(response gql.Response) boardPage {
		t.Helper()
		if len(response.Errors) != 0 { t.Fatalf("board page: %+v", response) }
		data, err := json.Marshal(response.Data)
		if err != nil { t.Fatal(err) }
		var decoded struct { Boards boardPage }
		if err := json.Unmarshal(data, &decoded); err != nil { t.Fatal(err) }
		if decoded.Boards.Rows == nil { t.Fatalf("board page lacks its rows array: %s", data) }
		return decoded.Boards
	}
	callPage := func(principal string, cursor *string) boardPage {
		t.Helper()
		args := map[string]any{"take": 2}
		if cursor != nil { args["cursor"] = *cursor }
		return parsePage(backend.ExecuteMCPTool(ctx, principal, "list_boards", args))
	}
	requireIDs := func(page boardPage, more bool, want ...string) {
		t.Helper()
		var ids []string
		for _, row := range page.Rows {
			ids = append(ids, row.ID)
			if !reflect.DeepEqual(row.Scores, [][]string{{"fixed arguments"}}) {
				t.Fatalf("board %s computed output = %v", row.ID, row.Scores)
			}
		}
		if !reflect.DeepEqual(ids, want) || (page.Next != nil) != more {
			t.Fatalf("board pagination: ids=%v more=%t, want ids=%v more=%t", ids, page.Next != nil, want, more)
		}
	}
	first := callPage("reader", nil)
	requireIDs(first, true, "1", "2")
	second := callPage("reader", first.Next)
	requireIDs(second, true, "3", "4")
	requireIDs(callPage("reader", second.Next), false, "5")
	scoped := callPage("row-denied", nil)
	requireIDs(scoped, true, "1", "3")
	requireIDs(callPage("row-denied", scoped.Next), false, "4", "5")

	rawList := mcpFixedRequest(t, "list_boards")
	rawList.Variables = map[string]any{"take": 3, "skip": 1, "cursor": map[string]any{"ID": "2"}}
	hiddenAnchor := graph.Execute(ctx, "row-denied", rawList)
	got = backend.ExecuteMCPTool(ctx, "row-denied", "list_boards", map[string]any{"take": 2, "cursor": *first.Next})
	if len(hiddenAnchor.Errors) != 0 {
		if !reflect.DeepEqual(got.Data, hiddenAnchor.Data) || !reflect.DeepEqual(got.Errors, hiddenAnchor.Errors) {
			t.Fatalf("hidden cursor error mismatch: MCP=%+v GraphQL=%+v", got, hiddenAnchor)
		}
	} else {
		if !reflect.DeepEqual(hiddenAnchor.Data, map[string]any{"boards": []any{}}) {
			t.Fatalf("GraphQL restarted from a hidden anchor: %+v", hiddenAnchor)
		}
		requireIDs(parsePage(got), false)
	}
}
`
