package pipeline

import (
	"strings"
	"testing"
)

func TestGeneratedMCPWritesUseApplicationConsentAndReceipts(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(mcpWriteAcceptanceSchema, "§", "`")
	}, strings.ReplaceAll(mcpWriteAcceptanceConsumer, "§", "`"))
}

const mcpWriteAcceptanceSchema = `package app

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{ Principal string }

// Note stores a message created by an approved caller.
type Note struct {
	_ struct{} §golem:"model;id=mcpwrite.Note;table=notes"§
	// ID is the caller-selected message identifier.
	ID string §db:"id" golem:"pk"§
}

// Consent authorizes one principal to run a fixed write against one target.
type Consent struct {
	_ struct{} §golem:"model;id=mcpwrite.Consent;table=write_consents"§
	// ID is the application-issued idempotency key.
	ID string §db:"id" golem:"pk"§
	// Principal is the trusted caller allowed to consume the consent.
	Principal string §db:"principal"§
	// Tool is the write tool covered by the consent.
	Tool string §db:"tool"§
	// Target is the message identifier covered by the consent.
	Target string §db:"target"§
	// State tracks reservation and commit within the same transaction.
	State string §db:"state"§
	// Operation binds a receipt to the fixed operation and catalog used.
	Operation string §db:"operation"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "mcp_write_acceptance")
	golem.Actor[Actor](schema)
	golem.Model[Note](schema)
	golem.Model[Consent](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Note) DefinePolicy(rules *golem.Rules[Note], _ Actor) {
	rules.CanRead(golem.All[Note]())
	rules.CanCreate(golem.All[Note]())
}

func (Consent) DefinePolicy(rules *golem.Rules[Consent], actor Actor) {
	rules.CanRead(Consents.Principal.Eq(actor.Principal))
}

func (Consent) GolemModel() golem.ModelSpec[Consent] {
	return golem.DefineModel(golem.GraphQL[Consent](golem.GraphQLHidden()))
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.Expose[Note](
		golem.GraphQLOperations(golem.GraphQLFindMany),
		golem.MCP(golem.MCPOperations(golem.MCPCreate), golem.MCPInput(Notes.ID), golem.MCPConfigure(golem.MCPCreate, golem.MCPMetadata(golem.MCPToolMetadata{Title: "Create a note", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: false}))),
	))
}

// PublishArgs selects the note to publish.
type PublishArgs struct {
	// Target is the identifier of the new note.
	Target string §golem:"graphql=target"§
}

// PublishNote creates a note through the approved publishing operation.
func PublishNote(ctx context.Context, caller *Caller[string], args PublishArgs) (string, error) {
	write := func(ctx context.Context, tx *CallerTx[string]) error {
		if probe, ok := ctx.Value(joinProbeKey{}).(func(context.Context) error); ok {
			return probe(ctx)
		}
		_, err := tx.Notes.Create(ctx, Notes.Create(Notes.ID.Create(args.Target)))
		return err
	}
	var escaped *CallerTx[string]
	joined, err := caller.JoinMCPTransaction(ctx, func(ctx context.Context, tx *CallerTx[string]) error {
		escaped = tx
		return write(ctx, tx)
	})
	if err != nil {
		return "", err
	}
	if joined {
		called := false
		if active, err := caller.JoinMCPTransaction(context.Background(), func(context.Context, *CallerTx[string]) error { called = true; return nil }); !active || err == nil || called {
			return "", errors.New("join without the admitted context did not fail closed")
		}
		_, err := escaped.Notes.Create(ctx, Notes.Create(Notes.ID.Create("escaped")))
		if err == nil || err.Error() != "P5_CUSTOM_OPERATION: operation has ended" {
			return "", errors.New("escaped join transaction was not rejected")
		}
		return args.Target, nil
	}
	err = caller.Transaction(ctx, func(tx *CallerTx[string]) error { return write(ctx, tx) })
	return args.Target, err
}

type joinProbeKey struct{}

// WithJoinProbe installs a test call to run inside the admitted transaction.
func WithJoinProbe(ctx context.Context, probe func(context.Context) error) context.Context {
	return context.WithValue(ctx, joinProbeKey{}, probe)
}

// ReceiptArgs identifies an app-owned receipt.
type ReceiptArgs struct {
	// Key is the approved operation key.
	Key string §golem:"graphql=key"§
}

// WriteStatus retrieves the state of a receipt owned by the caller.
func WriteStatus(ctx context.Context, caller *Caller[string], args ReceiptArgs) (string, error) {
	row, err := caller.Consents.FindUnique(ctx, Consents.ByID.Value(args.Key))
	if err != nil {
		return "", err
	}
	state, _ := golem.Value(row, Consents.State).Get()
	return state, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Mutation(operations, "publishNote", PublishNote, golem.ExposeGraphQL(), golem.MCP(), golem.MCPMetadata(golem.MCPToolMetadata{Title: "Publish note", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: false}))
	golem.Query(operations, "writeStatus", WriteStatus, golem.MCP(), golem.MCPMetadata(golem.MCPToolMetadata{Title: "Check write status", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false}))
}
`

const mcpWriteAcceptanceConsumer = `package acceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	gql "github.com/eleven-am/golem/go/graphql"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

type cancelBeforeCommit struct{}

func TestGeneratedMCPWrites(t *testing.T) {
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

	seed := func(key, tool, target string) {
		t.Helper()
		_, err := db.UnsafeSQLX().ExecContext(ctx,
			"INSERT INTO write_consents (id, principal, tool, target, state, operation) VALUES (?, ?, ?, ?, 'approved', '')",
			key, "alice", tool, target)
		if err != nil {
			t.Fatal(err)
		}
	}
	seed("crud", "create_note", "created")
	seed("custom", "publish_note", "published")
	seed("rollback", "publish_note", "retried")

	readConsent := func(ctx context.Context, tx *app.CallerTx[string], key string) (golem.Row[app.Consent], error) {
		return app.SystemEscape(tx).Consents.FindUnique(ctx, app.Consents.ByID.Value(key))
	}
	failRecord := true
	var claims, records atomic.Int64
	reportedReentry := make(chan error, 4)
	reentryCause := make(chan error, 2)
	reenter := func(ctx context.Context) error {
		pending, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		err := application.System().Transaction(pending, func(*app.SystemTx[string]) error {
			return errors.New("standalone system transaction unexpectedly entered")
		})
		reentryCause <- err
		return err
	}
	backend, err := application.MCP(gql.Config[string]{ReportInternalError: func(_ context.Context, err error) {
		t.Log(err)
		if strings.Contains(err.Error(), "standalone write would wait on the current SQLite transaction") {
			select {
			case reportedReentry <- err:
			default:
				t.Error("excess writer re-entry reports")
			}
		}
	}},
		gql.MCPWriteHooks[string, *app.CallerTx[string]]{
			Claim: func(ctx context.Context, principal string, tx *app.CallerTx[string], attempt gql.MCPWriteAttempt) (gql.MCPWriteClaim, error) {
				claims.Add(1)
				if attempt.IdempotencyKey == "claim-reentry" {
					return gql.MCPWriteClaim{}, reenter(ctx)
				}
				denied := gql.MCPWriteClaim{State: gql.MCPWriteDenied}
				row, err := readConsent(ctx, tx, attempt.IdempotencyKey)
				if errors.Is(err, golem.CodeNotFound) {
					return denied, nil
				}
				if err != nil {
					return gql.MCPWriteClaim{}, err
				}
				owner, _ := golem.Value(row, app.Consents.Principal).Get()
				tool, _ := golem.Value(row, app.Consents.Tool).Get()
				target, _ := golem.Value(row, app.Consents.Target).Get()
				state, _ := golem.Value(row, app.Consents.State).Get()
				operation, _ := golem.Value(row, app.Consents.Operation).Get()
				var approved any = map[string]any{"target": target}
				if tool == "create_note" {
					approved = map[string]any{"data": map[string]any{"id": target}}
				}
				expected, err := json.Marshal(approved)
				if err != nil {
					return gql.MCPWriteClaim{}, err
				}
				if owner != principal || tool != attempt.Tool || string(expected) != string(attempt.Arguments) ||
					attempt.OperationDigest == "" || attempt.CatalogDigest == "" {
					return denied, nil
				}
				digest := attempt.CatalogDigest + "/" + attempt.OperationDigest
				receipt := "consent/" + attempt.IdempotencyKey
				if state == "recorded" && operation == digest {
					return gql.MCPWriteClaim{State: gql.MCPWriteCommitted, Receipt: receipt}, nil
				}
				if state != "approved" {
					return denied, nil
				}
				_, err = app.SystemEscape(tx).Consents.Update(ctx, app.Consents.ByID.Value(attempt.IdempotencyKey),
					app.Consents.Update(app.Consents.State.Set("reserved"), app.Consents.Operation.Set(digest)))
				return gql.MCPWriteClaim{Execute: true, Receipt: receipt}, err
			},
			Record: func(ctx context.Context, _ string, tx *app.CallerTx[string], attempt gql.MCPWriteAttempt, receipt string) error {
				records.Add(1)
				row, err := readConsent(ctx, tx, attempt.IdempotencyKey)
				if err != nil {
					return err
				}
				state, _ := golem.Value(row, app.Consents.State).Get()
				target, _ := golem.Value(row, app.Consents.Target).Get()
				if state != "reserved" || receipt != "consent/"+attempt.IdempotencyKey {
					return errors.New("missing write reservation")
				}
				if _, err := app.SystemEscape(tx).Notes.FindUnique(ctx, app.Notes.ByID.Value(target)); err != nil {
					return err
				}
				_, err = app.SystemEscape(tx).Consents.Update(ctx, app.Consents.ByID.Value(attempt.IdempotencyKey),
					app.Consents.Update(app.Consents.State.Set("recorded")))
				if err == nil && attempt.IdempotencyKey == "record-reentry" {
					return reenter(ctx)
				}
				if cancel, ok := ctx.Value(cancelBeforeCommit{}).(context.CancelFunc); ok && err == nil {
					cancel()
				}
				if err == nil && attempt.IdempotencyKey == "rollback" && failRecord {
					return errors.New("receipt callback failed")
				}
				return err
			},
		})
	if err != nil {
		t.Fatal(err)
	}

	public, err := application.GraphQL(app.GraphQLConfig[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "alice", true },
		ReportInternalError:  func(_ context.Context, err error) { t.Errorf("public GraphQL: %v", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer public.Shutdown(context.Background())
	for _, private := range []string{"createNote(", "Consent"} {
		if strings.Contains(public.SDL(), private) {
			t.Fatalf("public SDL exposes %s", private)
		}
	}
	for _, name := range []string{"create_note", "publish_note"} {
		if !strings.Contains(string(backend.MCPCatalog()), name) {
			t.Fatalf("catalog lacks %s", name)
		}
	}

	execute := func(principal, tool, key string, variables map[string]any) gql.MCPWriteResult {
		return backend.ExecuteMCPWrite(ctx, principal, tool, key, variables)
	}
	check := func(result gql.MCPWriteResult, state gql.MCPWriteState, receipt string) {
		t.Helper()
		if result.State != state || result.Receipt != receipt {
			t.Fatalf("write = %+v, want %s %q", result, state, receipt)
		}
	}
	created := map[string]any{"data": map[string]any{"id": "created"}}
	bad := execute("alice", "create_note", "crud", map[string]any{"data": map[string]any{"id": false}})
	check(bad, gql.MCPWriteDenied, "")
	if claims.Load() != 0 || len(bad.Response.Errors) != 1 || bad.Response.Errors[0].Extensions["code"] != "BAD_USER_INPUT" {
		t.Fatalf("malformed call reached Claim or returned wrong error: claims=%d result=%+v", claims.Load(), bad)
	}
	check(execute("alice", "create_note", "missing", created), gql.MCPWriteDenied, "")
	check(execute("bob", "create_note", "crud", created), gql.MCPWriteDenied, "")
	check(execute("alice", "publish_note", "crud", map[string]any{"target": "created"}), gql.MCPWriteDenied, "")
	first := execute("alice", "create_note", "crud", created)
	check(first, gql.MCPWriteCommitted, "consent/crud")
	if len(first.Response.Errors) != 0 || first.Response.Data == nil {
		t.Fatalf("fresh CRUD response: %+v", first)
	}
	replay := execute("alice", "create_note", "crud", created)
	check(replay, gql.MCPWriteCommitted, "consent/crud")
	if replay.Response.Data != nil || records.Load() != 1 {
		t.Fatalf("replayed effect or response: records=%d result=%+v", records.Load(), replay)
	}
	check(execute("alice", "create_note", "crud", map[string]any{"data": map[string]any{"id": "different"}}), gql.MCPWriteDenied, "")
	check(execute("bob", "create_note", "crud", created), gql.MCPWriteDenied, "")

	custom := execute("alice", "publish_note", "custom", map[string]any{"target": "published"})
	check(custom, gql.MCPWriteCommitted, "consent/custom")
	customData, _ := custom.Response.Data.(map[string]any)
	if len(custom.Response.Errors) != 0 || customData["publishNote"] != "published" {
		t.Fatalf("fresh custom response: %+v", custom)
	}
	retry := map[string]any{"target": "retried"}
	check(execute("alice", "publish_note", "rollback", retry), gql.MCPWriteDenied, "")
	var state string
	if err := db.UnsafeSQLX().GetContext(ctx, &state, "SELECT state FROM write_consents WHERE id = 'rollback'"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.UnsafeSQLX().GetContext(ctx, &rows, "SELECT count(*) FROM notes WHERE id = 'retried'"); err != nil {
		t.Fatal(err)
	}
	if state != "approved" || rows != 0 || records.Load() != 3 {
		t.Fatalf("failed callback leaked changes: state=%s notes=%d records=%d", state, rows, records.Load())
	}
	failRecord = false
	check(execute("alice", "publish_note", "rollback", retry), gql.MCPWriteCommitted, "consent/rollback")
	if err := db.UnsafeSQLX().GetContext(ctx, &rows, "SELECT count(*) FROM notes"); err != nil {
		t.Fatal(err)
	}
	if rows != 3 || records.Load() != 4 {
		t.Fatalf("durable writes=%d, receipt callbacks=%d", rows, records.Load())
	}

	statusArgs := map[string]any{"key": "crud"}
	status := backend.ExecuteMCPTool(ctx, "alice", "write_status", statusArgs)
	statusData, _ := status.Data.(map[string]any)
	if len(status.Errors) != 0 || statusData["writeStatus"] != "recorded" {
		t.Fatalf("receipt status: %+v", status)
	}
	if status := backend.ExecuteMCPTool(ctx, "bob", "write_status", statusArgs); len(status.Errors) != 1 {
		t.Fatalf("receipt status was visible to a different caller: %+v", status)
	}

	seed("concurrent", "create_note", "single")
	started := make(chan struct{})
	done := make(chan gql.MCPWriteResult, 2)
	for range 2 {
		go func() {
			<-started
			done <- execute("alice", "create_note", "concurrent", map[string]any{"data": map[string]any{"id": "single"}})
		}()
	}
	close(started)
	fresh := 0
	for range 2 {
		result := <-done
		check(result, gql.MCPWriteCommitted, "consent/concurrent")
		if result.Response.Data != nil {
			fresh++
		}
	}
	if fresh != 1 || records.Load() != 5 {
		t.Fatalf("concurrent calls produced %d fresh results and %d total receipt writes", fresh, records.Load())
	}

	seed("cancel", "create_note", "cancelled")
	pending, cancel := context.WithCancel(ctx)
	defer cancel()
	pending = context.WithValue(pending, cancelBeforeCommit{}, context.CancelFunc(cancel))
	cancelled := backend.ExecuteMCPWrite(pending, "alice", "create_note", "cancel", map[string]any{"data": map[string]any{"id": "cancelled"}})
	check(cancelled, gql.MCPWriteDenied, "")
	if len(cancelled.Response.Errors) != 1 || cancelled.Response.Errors[0].Extensions["code"] != "MCP_WRITE_NOT_APPLIED" {
		t.Fatalf("cancellation did not report known rollback: %+v", cancelled)
	}
	if records.Load() != 6 {
		t.Fatal("cancellation did not reach the record-and-commit boundary")
	}
	if err := db.UnsafeSQLX().GetContext(ctx, &state, "SELECT state FROM write_consents WHERE id = 'cancel'"); err != nil {
		t.Fatal(err)
	}
	if err := db.UnsafeSQLX().GetContext(ctx, &rows, "SELECT count(*) FROM notes WHERE id = 'cancelled'"); err != nil {
		t.Fatal(err)
	}
	if state != "approved" || rows != 0 {
		t.Fatalf("cancellation between recording and commit retained state=%q rows=%d", state, rows)
	}

	seed("record-reentry", "create_note", "reentry")
	for _, key := range []string{"claim-reentry", "record-reentry"} {
		result := execute("alice", "create_note", key, map[string]any{"data": map[string]any{"id": "reentry"}})
		check(result, gql.MCPWriteDenied, "")
		if len(result.Response.Errors) != 1 || result.Response.Errors[0].Extensions["code"] != "MCP_WRITE_NOT_APPLIED" ||
			result.Response.Errors[0].Message != "MCP write was not applied" || result.Response.Data != nil {
			t.Fatalf("%s exposed the internal re-entry or returned an unstable result: %+v", key, result)
		}
		select {
		case reported := <-reportedReentry:
			select {
			case cause := <-reentryCause:
				if cause == nil || !errors.Is(reported, cause) {
					t.Fatalf("%s report lost the original transaction error: report=%v cause=%v", key, reported, cause)
				}
			default:
				t.Fatalf("%s reported a cause without attempting re-entry", key)
			}
		default:
			t.Fatalf("%s did not report the writer re-entry cause", key)
		}
		if len(reportedReentry) != 0 {
			t.Fatalf("%s reported the writer re-entry cause more than once", key)
		}
	}
	if err := db.UnsafeSQLX().GetContext(ctx, &state, "SELECT state FROM write_consents WHERE id = 'record-reentry'"); err != nil {
		t.Fatal(err)
	}
	if err := db.UnsafeSQLX().GetContext(ctx, &rows, "SELECT count(*) FROM notes WHERE id = 'reentry'"); err != nil {
		t.Fatal(err)
	}
	if state != "approved" || rows != 0 {
		t.Fatalf("receipt re-entry retained state=%q rows=%d", state, rows)
	}
	seed("joined-reentry", "publish_note", "reentry")
	withProbe := app.WithJoinProbe(ctx, reenter)
	result := backend.ExecuteMCPWrite(withProbe, "alice", "publish_note", "joined-reentry", map[string]any{"target": "reentry"})
	check(result, gql.MCPWriteDenied, "")
	select {
	case cause := <-reentryCause:
		if cause == nil || !strings.Contains(cause.Error(), "standalone write would wait on the current SQLite transaction") { t.Fatalf("join re-entry: %v", cause) }
	default:
		t.Fatal("joined resolver did not reach the standby writer probe")
	}
	if records.Load() != 7 {
		t.Fatalf("failed joined writer reached Record: %d", records.Load())
	}

	caller, err := application.ForPrincipal(ctx, "alice")
	if err != nil { t.Fatal(err) }
	joined, err := caller.JoinMCPTransaction(ctx, func(context.Context, *app.CallerTx[string]) error {
		t.Fatal("ordinary caller unexpectedly ran the join callback")
		return nil
	})
	if joined || err != nil { t.Fatalf("ordinary join = %v, %v", joined, err) }

	request := httptest.NewRequest("POST", "/graphql", strings.NewReader(§{"query":"mutation { publishNote(target: \"public\") }"}§))
	request.Header.Set("Content-Type","application/json")
	recorder := httptest.NewRecorder()
	public.Handler().ServeHTTP(recorder,request)
	if recorder.Code != 200 || strings.TrimSpace(recorder.Body.String()) != §{"data":{"publishNote":"public"}}§ {
		t.Fatalf("public mutation: %d %s", recorder.Code, recorder.Body.String())
	}

}
`
