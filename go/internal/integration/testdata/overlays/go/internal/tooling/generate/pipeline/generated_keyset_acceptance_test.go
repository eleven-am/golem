package pipeline

import (
	"strings"
	"testing"
)

func TestFreshGeneratedKeysetPageHTTP(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(generatedKeysetSchema, "§", "`")
	}, generatedKeysetConsumer)
}

const generatedKeysetSchema = `package app

import (
 "context"
 "github.com/eleven-am/golem/go/golem"
)

type Actor struct{ Name string; DeniedID int64 }

// Note is a record visible to the owning caller.
type Note struct {
	_ struct{} §golem:"model;id=keyset.Note;table=notes"§
	// ID is the stable note identifier.
	ID int64 §db:"id" golem:"pk"§
	// Owner identifies the caller who can see this note.
	Owner string §db:"owner"§
	// Score ranks the note for browsing.
	Score *int32 §db:"score"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "generated_keyset")
	golem.Actor[Actor](schema)
	golem.Model[Note](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Note) DefinePolicy(rules *golem.Rules[Note], actor Actor) {
	rules.CanRead(Notes.Owner.Eq(actor.Name).And(Notes.ID.Ne(actor.DeniedID)))
}

// BeforeFindMany narrows the browse operation without changing its order.
func (Note) BeforeFindMany(_ context.Context, request *NoteFindManyRequest) error {
	request.AppendOptions(Notes.Where(Notes.ID.Ne(6)))
	return nil
}
`

const generatedKeysetConsumer = `package acceptance_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestGeneratedKeysetHTTP(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil { t.Fatal(err) }
	defer db.Close()
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil { t.Fatal(err) }
	var deniedID int64
	application, err := app.Open(ctx, app.Config[string]{
		Database: db, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(_ context.Context, principal string) (app.Actor, error) {
			return app.Actor{Name:principal, DeniedID:deniedID}, nil
		},
	})
	if err != nil { t.Fatal(err) }
	if _, err := db.UnsafeSQLX().ExecContext(ctx, "INSERT INTO notes (id, owner, score) VALUES (1, 'alice', NULL), (2, 'alice', 1), (3, 'alice', 1), (4, 'alice', 2), (5, 'bob', 1), (6, 'alice', 3)"); err != nil {
		t.Fatal(err)
	}
	graph, err := application.GraphQL(app.GraphQLConfig[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "alice", true },
		ReportInternalError: func(_ context.Context, err error) { t.Error(err) },
	})
	if err != nil { t.Fatal(err) }
	defer graph.Shutdown(context.Background())
	query := "query ($after: String) { notes(first: 2, orderBy: [{score: asc}], after: $after) { items { id } next } }"
	read := func(cursor string) ([]string, string) {
		t.Helper()
		variables := map[string]any{}
		if cursor != "" { variables["after"] = cursor }
		payload, err := json.Marshal(map[string]any{"query":query,"variables":variables})
		if err != nil { t.Fatal(err) }
		request := httptest.NewRequestWithContext(ctx,http.MethodPost,"/", strings.NewReader(string(payload)))
		request.Header.Set("Content-Type","application/json")
		reply := httptest.NewRecorder()
		graph.Handler().ServeHTTP(reply,request)
		var response struct {
			Data struct { Notes struct { Items []struct{ ID string }; Next *string } }
			Errors []any
		}
		if err := json.Unmarshal(reply.Body.Bytes(), &response); err != nil || len(response.Errors) != 0 {
			t.Fatalf("page %s, error %v", reply.Body.String(), err)
		}
		var ids []string
		for _, row := range response.Data.Notes.Items { ids = append(ids, row.ID) }
		if response.Data.Notes.Next == nil { return ids, "" }
		return ids, *response.Data.Notes.Next
	}
	ids, next := read("")
	if !reflect.DeepEqual(ids, []string{"1","2"}) || next == "" {
		t.Fatalf("first page = %v, next = %q",ids,next)
	}
	if _, err := db.UnsafeSQLX().ExecContext(ctx, "DELETE FROM notes WHERE id = 2"); err != nil { t.Fatal(err) }
	deniedID = 3
	ids, next = read(next)
	if !reflect.DeepEqual(ids, []string{"4"}) || next != "" {
		t.Fatalf("last page = %v, next = %q", ids,next)
	}
}
`
