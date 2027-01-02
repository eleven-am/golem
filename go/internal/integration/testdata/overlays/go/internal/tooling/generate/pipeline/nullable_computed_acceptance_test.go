package pipeline

import (
	"fmt"
	"strings"
	"testing"
)

func TestFreshGeneratedNullableComputedScalars(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		scalars := []struct{ name, goType, value string }{
			{"Boolean", "bool", "false"},
			{"Int", "int32", "0"},
			{"Float", "float64", "1.25"},
			{"String", "string", "\"\""},
			{"BigInt", "int64", "9007199254740993"},
			{"Decimal", "golem.Decimal", "mustValue(golem.ParseDecimal(\"12.5\"))"},
			{"UUID", "golem.UUID", "golem.UUID{1}"},
			{"Date", "golem.Date", "mustValue(golem.ParseDate(\"2024-02-29\"))"},
			{"Time", "golem.Time", "mustValue(golem.ParseTime(\"12:34:56.123456\"))"},
			{"DateTime", "time.Time", "time.Date(2024, 2, 29, 12, 34, 56, 123456000, time.FixedZone(\"offset\", 3600))"},
			{"Bytes", "[]byte", "[]byte{0, 1, 2}"},
			{"JSON", "golem.JSON[any]", "mustValue(golem.NewJSONDocument[any]([]byte(`{\"n\":1}`)))"},
		}
		var model strings.Builder
		model.WriteString(strings.ReplaceAll(nullableComputedSchema, "§", "`"))
		for _, scalar := range scalars {
			fmt.Fprintf(&model, "golem.ComputedField(schema, %q, golem.GraphQL%s(), Note{}.%s)\n", "optional"+scalar.name, scalar.name, scalar.name)
		}
		model.WriteString("}\n")
		for _, scalar := range scalars {
			fmt.Fprintf(&model, `func (Note) %[1]s(_ context.Context, _ golem.Row[Note], args Args) (*%[2]s, error) {
				if args.Missing { return nil, nil }
				value := %[2]s(%[3]s)
				return &value, nil
			}
			`, scalar.name, scalar.goType, scalar.value)
		}
		return model.String()
	}, nullableComputedConsumer)
}

const nullableComputedSchema = `package app

import (
	"context"
	"time"

	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{}
type Args struct{ Missing bool }
type NoArgs struct{}

type Note struct {
	_ struct{} §golem:"model;id=nullablecomputed.Note;table=notes"§
	ID int64 §db:"id" golem:"pk"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nullable_computed")
	golem.Actor[Actor](schema)
	golem.Model[Note](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Note) DefinePolicy(rules *golem.Rules[Note], _ Actor) {
	rules.CanRead(golem.All[Note]())
}

func mustValue[T any](value T, err error) T {
	if err != nil { panic(err) }
	return value
}

func (Note) Required(context.Context, golem.Row[Note], NoArgs) (string, error) {
	return "required", nil
}

func loadDates(_ context.Context, ids []int64, args Args) (map[int64]*time.Time, error) {
	results := make(map[int64]*time.Time, len(ids))
	for _, id := range ids {
		var result *time.Time
		if !args.Missing {
			value := time.Date(2024, 2, 29, 11, 34, 56, 123456000, time.UTC)
			result = &value
		}
		results[id] = result
	}
	return results, nil
}

func (Note) DefineGraphQL(schema *golem.GraphQLModel[Note]) {
	golem.ComputedField(schema, "plain", golem.GraphQLString(), Note{}.Required)
	golem.ComputedField(schema, "explicit", golem.GraphQLString().NonNull(), Note{}.Required)
	golem.BatchedComputedField(schema, "batchDateTime", golem.GraphQLDateTime(), Notes.ID, loadDates, 8)
`

const nullableComputedConsumer = `package acceptance_test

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
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestComputedScalars(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil { t.Fatal(err) }
	defer db.Close()
	application, err := app.Open(ctx, app.Config[string]{
		Database: db,
		ResolvePrincipal: func(context.Context, string) (app.Actor, error) { return app.Actor{}, nil },
	})
	if err != nil { t.Fatal(err) }
	if _, err := application.System().Notes.Create(ctx, app.Notes.Create(app.Notes.ID.Create(1))); err != nil { t.Fatal(err) }
	graph, err := application.GraphQL(app.GraphQLConfig[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "caller", true },
		ReportInternalError: func(_ context.Context, err error) { t.Error(err) },
	})
	if err != nil { t.Fatal(err) }
	defer graph.Shutdown(context.Background())

	fields := []struct {
		name, scalar string
		value any
	}{
		{"optionalBoolean", "Boolean", false},
		{"optionalInt", "Int", float64(0)},
		{"optionalFloat", "Float", 1.25},
		{"optionalString", "String", ""},
		{"optionalBigInt", "BigInt", "9007199254740993"},
		{"optionalDecimal", "Decimal", "12.5"},
		{"optionalUUID", "UUID", "01000000-0000-0000-0000-000000000000"},
		{"optionalDate", "Date", "2024-02-29"},
		{"optionalTime", "Time", "12:34:56.123456"},
		{"optionalDateTime", "DateTime", "2024-02-29T11:34:56.123456Z"},
		{"batchDateTime", "DateTime", "2024-02-29T11:34:56.123456Z"},
		{"optionalBytes", "Bytes", "AAEC"},
		{"optionalJSON", "JSON", map[string]any{"n":float64(1)}},
	}
	query := "query { notes(first: 1) { items { plain explicit"
	want := map[string]any{"plain":"required", "explicit":"required"}
	for _, field := range fields {
		declaration := field.name+"(missing: Boolean!): "+field.scalar
		if !strings.Contains(graph.SDL(), declaration+"\n") {
			t.Errorf("missing nullable declaration %q", declaration)
		}
		query += " "+field.name+"(missing:false) absent"+field.name+": "+field.name+"(missing:true)"
		want[field.name] = field.value
		want["absent"+field.name] = nil
	}
	for _, name := range []string{"plain", "explicit"} {
		if !strings.Contains(graph.SDL(), name+": String!\n") {
			t.Errorf("missing non-null declaration for %s", name)
		}
	}
	query += " } } }"
	payload, err := json.Marshal(map[string]string{"query":query})
	if err != nil { t.Fatal(err) }
	req := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	graph.Handler().ServeHTTP(rec, req)
	var response struct {
		Errors []any
		Data struct { Notes struct { Items []map[string]any } }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	if rec.Code != http.StatusOK || len(response.Errors) != 0 ||
		!reflect.DeepEqual(response.Data.Notes.Items, []map[string]any{want}) {
		t.Fatalf("unexpected GraphQL response %d: %s", rec.Code, rec.Body.String())
	}
}
`
