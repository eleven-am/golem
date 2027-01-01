package pipeline

import (
	"strings"
	"testing"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestFreshGeneratedNullableUniqueGraphQLUpdates(t *testing.T) {
	runGeneratedDTOConsumerWithProviders(t, "scalarsets", nullableUniqueSchema, nullableUniqueGraphQLConsumer, compilerir.SQLite, compilerir.PostgreSQL)
}

func nullableUniqueSchema(string) string {
	return strings.ReplaceAll(`package app

import "github.com/eleven-am/golem/go/golem"

type Actor struct{}

type User struct {
	_     struct{}           §golem:"model;id=nullable_unique.User;table=users"§
	ID    golem.UUID         §db:"id" golem:"pk"§
	Email golem.Null[string] §db:"email" golem:"unique"§
}

type Category struct {
	_          struct{}   §golem:"model;id=nullable_unique.Category;table=categories"§
	_          struct{}   §golem:"unique=uq_user_name(user_id,name)"§
	_          struct{}   §golem:"unique=uq_user_builtin(user_id,builtin_key)"§
	ID         golem.UUID         §db:"id" golem:"pk"§
	UserID     golem.UUID         §db:"user_id"§
	Name       string             §db:"name"§
	BuiltinKey golem.Null[string] §db:"builtin_key" golem:"immutable"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nullable_unique")
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Model[Category](schema)
	golem.Providers(schema, golem.SQLite, golem.PostgreSQL)
}

func (User) DefinePolicy(rules *golem.Rules[User], _ Actor) {
	rules.CanRead(golem.All[User]())
	rules.CanCreate(golem.All[User]())
	rules.CanUpdate(golem.All[User]())
}

func (Category) DefinePolicy(rules *golem.Rules[Category], _ Actor) {
	rules.CanRead(golem.All[Category]())
	rules.CanCreate(golem.All[Category]())
	rules.CanUpdate(golem.All[Category]())
}
`, "§", "`")
}

const nullableUniqueGraphQLConsumer = `package acceptance_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	app "example.test/home"
	"github.com/eleven-am/golem/go/provider"
	postgresql "github.com/eleven-am/golem/go/provider/postgresql"
	sqlite "github.com/eleven-am/golem/go/provider/sqlite"
)

type nullableUniqueResponse struct {
	Data   map[string]json.RawMessage
	Errors []struct {
		Message    string
		Extensions map[string]any
	}
}

func TestNullableUniqueGraphQLUpdates(t *testing.T) {
	ctx := context.Background()
	var database *provider.Database
	var err error
	switch os.Getenv("GOLEM_OBJECT_PROVIDER") {
	case "sqlite":
		database, err = sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	case "postgresql":
		database, err = postgresql.Open(ctx, postgresql.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	default:
		t.Fatal("unexpected nullable unique provider")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	application, err := app.Open(ctx, app.Config[string]{Database: database, ResolvePrincipal: func(context.Context, string) (app.Actor, error) { return app.Actor{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	server, err := application.GraphQL(app.GraphQLConfig[string]{PrincipalFromContext: func(context.Context) (string, bool) { return "viewer", true }, ReportInternalError: func(_ context.Context, err error) { t.Errorf("internal GraphQL error: %v", err) }})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	first := "00000000-0000-0000-0000-000000000001"
	second := "00000000-0000-0000-0000-000000000002"
	for index := 1; index <= 3; index++ {
		var email any
		if index == 3 {
			email = "taken@example.test"
		}
		response := nullableUniqueRequest(t, handler, "mutation($data:UserCreateInput!){createUser(data:$data){id email}}", map[string]any{"data": map[string]any{"id": fmt.Sprintf("00000000-0000-0000-0000-%012d", index), "email": email}})
		nullableUniqueResult(t, response, "createUser")
	}
	updateUser := "mutation($where:UserWhereUniqueInput!,$data:UserUpdateInput!){updateUser(where:$where,data:$data){id email}}"
	t.Run("NULL to value and back", func(t *testing.T) {
		response := nullableUniqueRequest(t, handler, updateUser, map[string]any{"where": map[string]any{"ID": first}, "data": map[string]any{"email": map[string]any{"set": "first@example.test"}}})
		if value := nullableUniqueResult(t, response, "updateUser")["email"]; value != "first@example.test" {
			t.Fatalf("updated email=%v", value)
		}
		if value := nullableUniqueRead(t, handler, "users", "id email", first)["email"]; value != "first@example.test" {
			t.Fatalf("persisted email=%v", value)
		}
		response = nullableUniqueRequest(t, handler, updateUser, map[string]any{"where": map[string]any{"ID": first}, "data": map[string]any{"email": map[string]any{"setNull": true}}})
		if value := nullableUniqueResult(t, response, "updateUser")["email"]; value != nil {
			t.Fatalf("cleared email=%v", value)
		}
		if value := nullableUniqueRead(t, handler, "users", "id email", first)["email"]; value != nil {
			t.Fatalf("persisted cleared email=%v", value)
		}
	})
	t.Run("non-NULL unique collision", func(t *testing.T) {
		response := nullableUniqueRequest(t, handler, updateUser, map[string]any{"where": map[string]any{"ID": second}, "data": map[string]any{"email": map[string]any{"set": "taken@example.test"}}})
		nullableUniqueGraphQLConflict(t, response)
		if value := nullableUniqueRead(t, handler, "users", "id email", second)["email"]; value != nil {
			t.Fatalf("conflict changed email=%v", value)
		}
	})
	for index, name := range []string{"original", "occupied"} {
		response := nullableUniqueRequest(t, handler, "mutation($data:CategoryCreateInput!){createCategory(data:$data){id name builtinKey}}", map[string]any{"data": map[string]any{"id": fmt.Sprintf("00000000-0000-0000-0000-%012d", index+10), "userID": first, "name": name, "builtinKey": nil}})
		nullableUniqueResult(t, response, "createCategory")
	}
	category := "00000000-0000-0000-0000-000000000010"
	updateCategory := "mutation($where:CategoryWhereUniqueInput!,$data:CategoryUpdateInput!){updateCategory(where:$where,data:$data){id name builtinKey}}"
	t.Run("rename with another NULL composite unique", func(t *testing.T) {
		response := nullableUniqueRequest(t, handler, updateCategory, map[string]any{"where": map[string]any{"ID": category}, "data": map[string]any{"name": map[string]any{"set": "renamed"}}})
		row := nullableUniqueResult(t, response, "updateCategory")
		if row["name"] != "renamed" || row["builtinKey"] != nil {
			t.Fatalf("rename result=%v", row)
		}
		row = nullableUniqueRead(t, handler, "categories", "id name builtinKey", category)
		if row["name"] != "renamed" || row["builtinKey"] != nil {
			t.Fatalf("persisted rename=%v", row)
		}
		response = nullableUniqueRequest(t, handler, updateCategory, map[string]any{"where": map[string]any{"ID": category}, "data": map[string]any{"name": map[string]any{"set": "occupied"}}})
		nullableUniqueGraphQLConflict(t, response)
		if value := nullableUniqueRead(t, handler, "categories", "id name builtinKey", category)["name"]; value != "renamed" {
			t.Fatalf("conflict changed name=%v", value)
		}
	})
}

func nullableUniqueRequest(t *testing.T, handler http.Handler, query string, variables map[string]any) nullableUniqueResponse {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", recorder.Code, recorder.Body.String())
	}
	var response nullableUniqueResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func nullableUniqueResult(t *testing.T, response nullableUniqueResponse, root string) map[string]any {
	t.Helper()
	if len(response.Errors) != 0 {
		t.Fatalf("%s errors=%+v", root, response.Errors)
	}
	var row map[string]any
	if err := json.Unmarshal(response.Data[root], &row); err != nil || row == nil {
		t.Fatalf("%s result=%s err=%v", root, response.Data[root], err)
	}
	return row
}

func nullableUniqueRead(t *testing.T, handler http.Handler, root, selection, id string) map[string]any {
	t.Helper()
	response := nullableUniqueRequest(t, handler, "query { "+root+" { items { "+selection+" } } }", nil)
	if len(response.Errors) != 0 {
		t.Fatalf("%s read errors=%+v", root, response.Errors)
	}
	var page struct{ Items []map[string]any }
	if err := json.Unmarshal(response.Data[root], &page); err != nil {
		t.Fatal(err)
	}
	for _, row := range page.Items {
		if row["id"] == id {
			return row
		}
	}
	t.Fatalf("%s row %s missing", root, id)
	return nil
}

func nullableUniqueGraphQLConflict(t *testing.T, response nullableUniqueResponse) {
	t.Helper()
	if len(response.Errors) != 1 || response.Errors[0].Extensions["code"] != "CONFLICT" {
		t.Fatalf("unique collision response=%+v", response)
	}
}
`
