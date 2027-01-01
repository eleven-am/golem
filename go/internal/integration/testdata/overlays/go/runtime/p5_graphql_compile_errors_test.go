package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	publicgraphql "github.com/eleven-am/golem/go/graphql"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
)

const compileErrorMarker = "private-driver-token"

var compileErrorLimits = publicgraphql.Limits{MaxInputDepth: 4, MaxInputNodes: 6, MaxListItems: 3, MaxDepth: 3, MaxSelectedFields: 4, MaxAliases: 2}

type compileErrorCase struct {
	name       string
	query      string
	variables  map[string]any
	message    string
	path       []any
	extensions map[string]any
}

func compileErrorCases() []compileErrorCase {
	listVariable := `query($w: UserWhereInput) { users(where: $w) { items { id } } }`
	return []compileErrorCase{
		{name: "first-over-maximum", query: `{ users(first: 1000) { items { id } } }`, message: "Argument first on User must be between 1 and 499", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "first", "min": 1, "max": 499}},
		{name: "first-zero", query: `{ users(first: 0) { items { id } } }`, message: "Argument first on User must be between 1 and 499", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "first", "min": 1, "max": 499}},
		{name: "first-negative", query: `{ users(first: -1) { items { id } } }`, message: "Argument first on User must be between 1 and 499", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "first", "min": 1, "max": 499}},
		{name: "child-take-zero", query: `{ users(first: 1) { items { posts(take: 0) { id } } } }`, message: "Argument take on Post must not be 0", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "take"}},
		{name: "child-take-negative-without-order-by", query: `{ users(first: 1) { items { posts(take: -1) { id } } } }`, message: "Argument take on Post is negative and requires orderBy", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "take"}},
		{name: "invalid-after", query: `{ users(after: "invalid") { items { id } } }`, message: "The list continuation is invalid. Restart from the first page.", path: []any{"users"},
			extensions: map[string]any{"code": "CURSOR_INVALID"}},
		{name: "where-null", query: `{ users(where: null) { items { id } } }`, message: "Argument where on User cannot be null", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where"}},
		{name: "uuid-literal-with-marker", query: `{ users(where: {id: {equals: "` + compileErrorMarker + `"}}) { items { id } } }`, message: "Input where.id.equals on User is not a valid UUID", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "where.id.equals"}},
		{name: "uuid-variable-with-marker", query: `query($u: UUID!) { users(where: {id: {equals: $u}}) { items { id } } }`, variables: map[string]any{"u": compileErrorMarker},
			message: "Input where.id.equals on User is not a valid UUID", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "where.id.equals"}},
		{name: "uuid-not-canonical", query: `{ users(where: {id: {equals: "00000000-0000-0000-0000-00000000000A"}}) { items { id } } }`, message: "Input where.id.equals on User is not a canonical UUID", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "where.id.equals"}},
		{name: "string-with-nul", query: listVariable, variables: map[string]any{"w": map[string]any{"name": map[string]any{"equals": "a\x00b"}}},
			message: "Input where.name.equals on User must not contain NUL characters", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "INVALID_VALUE", "argument": "where.name.equals"}},
		{name: "null-field-condition-in-list", query: listVariable, variables: map[string]any{"w": map[string]any{"NOT": []any{map[string]any{"name": map[string]any{"equals": "a"}}, map[string]any{"name": nil}}}},
			message: "Input where.NOT[1].name on User cannot be null", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where.NOT[1].name"}},
		{name: "order-by-duplicate", query: `{ users(orderBy: [{id: asc}, {id: desc}]) { items { id } } }`, message: "Argument orderBy on User names a field more than once", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "orderBy"}},
		{name: "order-by-empty", query: `{ users(orderBy: []) { items { id } } }`, message: "Argument orderBy on User must not be empty", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "orderBy"}},
		{name: "order-by-two-members", query: `{ users(orderBy: [{id: asc, name: asc}]) { items { id } } }`, message: "Input orderBy[0] on User must set exactly one member", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "orderBy[0]"}},
		{name: "where-empty", query: `{ users(where: {}) { items { id } } }`, message: "Argument where on User must not be empty", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where"}},
		{name: "and-empty", query: `{ users(where: {AND: []}) { items { id } } }`, message: "Input where.AND on User must not be empty", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where.AND"}},
		{name: "field-condition-empty", query: `{ users(where: {name: {}}) { items { id } } }`, message: "Input where.name on User must not be empty", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where.name"}},
		{name: "all-with-sibling", query: `{ users(where: {all: true, name: {equals: "x"}}) { items { id } } }`, message: "Input where.all on User must be the only member and Boolean", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where.all"}},
		{name: "relation-filter-empty", query: `{ users(where: {friendshipsFrom: {}}) { items { id } } }`, message: "Input where.friendshipsFrom on User must not be empty", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where.friendshipsFrom"}},
		{name: "relation-filter-null", query: `{ users(where: {posts: {some: null}}) { items { id } } }`, message: "Input where.posts.some on User cannot be null", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where.posts.some"}},
		{name: "relation-count-where-empty", query: `{ users { items { _count { posts(where: {}) } } } }`, message: "Argument where on Post must not be empty", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "argument": "where"}},
		{name: "input-list-items", query: `{ users(where: {OR: [{all: true}, {all: true}, {all: true}, {all: true}]}) { items { id } } }`, message: "Input exceeds MaxListItems (3)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxListItems", "max": 3}},
		{name: "input-list-items-in-operand", query: listVariable, variables: map[string]any{"w": map[string]any{"name": map[string]any{"in": []any{"a", "b", "c", "d"}}}},
			message: "Input exceeds MaxListItems (3)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxListItems", "max": 3}},
		{name: "input-depth", query: `{ users(where: {OR: [{OR: [{OR: [{OR: [{all: true}]}]}]}]}) { items { id } } }`, message: "Input exceeds MaxInputDepth (4)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxInputDepth", "max": 4}},
		{name: "input-nodes", query: `{ users(where: {AND: [{name: {equals: "a"}}, {name: {equals: "b"}}, {name: {equals: "c"}}], OR: [{name: {equals: "a"}}, {name: {equals: "b"}}, {name: {equals: "c"}}]}) { items { id } } }`,
			message: "Input exceeds MaxInputNodes (6)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxInputNodes", "max": 6}},
		{name: "selection-depth", query: `{ users(first: 1) { items { posts(take: 1) { comments(take: 1) { replies(take: 1) { id } } } } } }`, message: "Selection exceeds MaxDepth (3)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxDepth", "max": 3}},
		{name: "selection-fields", query: `{ users { items { id name posts { id } comments { id } } } }`, message: "Selection exceeds MaxSelectedFields (4)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxSelectedFields", "max": 4}},
		{name: "selection-aliases", query: `{ users { items { x: id y: name z: id } } }`, message: "Selection exceeds MaxAliases (2)", path: []any{"users"},
			extensions: map[string]any{"code": "BAD_USER_INPUT", "reason": "LIMIT_EXCEEDED", "limit": "MaxAliases", "max": 2}},
		{name: "every-root-skipped", query: `query($skip: Boolean!) { users @skip(if: $skip) { items { id } } }`, variables: map[string]any{"skip": true}, message: "Selection must not be empty",
			extensions: map[string]any{"code": "BAD_USER_INPUT"}},
	}
}

// These are pre-execution refusals: use the real generated compiler/server,
// with no database or mutation executor that could hide an accidental begin.
func TestGraphQLCompileErrorsAreTypedAndPrecise(t *testing.T) {
	var begins atomic.Int64
	fixture := schematest.NewSubscribedSocialMutation(t)
	bundle, compilation := p5GraphQLBundle(t, fixture.Bundle)
	document, err := graphqlschema.Build(compilation)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := publicgraphql.NewGeneratedExecutor(publicgraphql.GeneratedExecutorConfig[int]{
		Bundle: bundle, Limits: compileErrorLimits,
		BeginCaller: func(context.Context, int) (publicgraphql.CallerExecution, error) {
			begins.Add(1)
			return nil, fmt.Errorf("compile refusal unexpectedly began caller execution")
		},
		ReportInternalError: func(_ context.Context, err error) { t.Error(err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := publicgraphql.NewServer(document.SDL, publicgraphql.Config[int]{
		PrincipalFromContext: func(context.Context) (int, bool) { return 1, true },
		ContractFingerprint:  bundle.Contract().Fingerprint(),
		ReportInternalError:  func(_ context.Context, err error) { t.Error(err) },
	}, executor)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range allCompileErrorCases() {
		t.Run(test.name, func(t *testing.T) {
			response := server.Execute(context.Background(), 1, publicgraphql.Request{Query: test.query, Variables: test.variables})
			if response.Data != nil || len(response.Errors) != 1 {
				t.Fatalf("response=%#v want exactly one error and no data", response)
			}
			failure := response.Errors[0]
			if failure.Message != test.message {
				t.Fatalf("message=%q want %q", failure.Message, test.message)
			}
			if !reflect.DeepEqual(failure.Path, test.path) {
				t.Fatalf("path=%#v want %#v", failure.Path, test.path)
			}
			if !reflect.DeepEqual(failure.Extensions, test.extensions) {
				t.Fatalf("extensions=%#v want %#v", failure.Extensions, test.extensions)
			}
			encoded, err := json.Marshal(response)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), compileErrorMarker) {
				t.Fatalf("response echoes caller text: %s", encoded)
			}
		})
	}
	if count := begins.Load(); count != 0 {
		t.Fatalf("compile refusals began %d caller executions; no SQL may run", count)
	}
}
