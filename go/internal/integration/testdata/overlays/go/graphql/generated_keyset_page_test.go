package graphql

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
)

type generatedPageExecutionSpy struct {
	pages [][]golem.RuntimeModelRow
	reads []golem.FrozenReadRequest
}

func (*generatedPageExecutionSpy) ExecuteFrozenRead(context.Context, golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	return nil, fmt.Errorf("generated page bypassed its execution boundary")
}

func (spy *generatedPageExecutionSpy) ExecuteGeneratedListPage(_ context.Context, request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	spy.reads = append(spy.reads, request)
	rows := spy.pages[0]
	spy.pages = spy.pages[1:]
	return rows, nil
}

func TestGeneratedKeysetRootContinuesAndRefusesChangedArguments(t *testing.T) {
	compilation, _ := generatedTestCompilation(t)
	compilation.Contract.GraphQLABIVersion = compilerir.KeysetGraphQLABIVersion
	sdl, err := graphqlschema.Build(compilation)
	if err != nil {
		t.Fatal(err)
	}
	post := generatedTestContract(t, compilation.Contract, "Post")
	model := generatedTestModel(t, compilation.Model, post.ModelID)
	field := generatedTestField(t, model, "ID")
	spy := &generatedPageExecutionSpy{}
	var rows []golem.RuntimeModelRow
	for index := 1; index <= 4; index++ {
		id, err := golem.ParseUUID(fmt.Sprintf("00000000-0000-0000-0000-%012d", index))
		if err != nil {
			t.Fatal(err)
		}
		row, err := golem.RuntimeModelReadRow(generatedTestModelID(t, model.ID), golem.RuntimePresentReadCell(generatedTestFieldID(t, field.ID), id, nil))
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	spy.pages = [][]golem.RuntimeModelRow{rows[:3], rows[2:]}
	var callers []int
	executor, err := NewGeneratedExecutor(GeneratedExecutorConfig[int]{
		Bundle: generatedTestBundle(t, compilation),
		BeginCaller: func(_ context.Context, principal int) (CallerExecution, error) {
			callers = append(callers, principal)
			return spy, nil
		},
		ReportInternalError: func(_ context.Context, err error) { t.Error(err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(sdl.SDL, Config[int]{
		PrincipalFromContext: func(context.Context) (int, bool) { return 1, true },
		ReportInternalError:  func(_ context.Context, err error) { t.Error(err) },
	}, executor)
	if err != nil {
		t.Fatal(err)
	}
	query := "query($first: Int!, $after: String) { page: " + post.Roots.FindMany + "(first:$first, after:$after) { entries:items { id } more:next } }"
	first := decodedResponse(server.Execute(t.Context(), 1, Request{Query: query, Variables: map[string]any{"first": 2}}))
	if len(first.Errors) != 0 {
		t.Fatalf("first page: %+v", first)
	}
	page := first.Data.(map[string]any)["page"].(map[string]any)
	token, ok := page["more"].(string)
	if !ok || token == "" || len(page["entries"].([]map[string]any)) != 2 {
		t.Fatalf("first envelope: %+v", page)
	}
	for _, invalid := range []struct {
		name     string
		cursor   string
		first    int
		argument string
	}{
		{name: "checksum", cursor: token[:len(token)-1], first: 2},
		{name: "first", cursor: token, first: 3},
		{name: "where", cursor: token, first: 2, argument: `,where:{title:{contains:"go"}}`},
		{name: "order", cursor: token, first: 2, argument: `,orderBy:[{title:asc}]`},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			query := strings.Replace(query, "after:$after", "after:$after"+invalid.argument, 1)
			rejected := server.Execute(t.Context(), 2, Request{Query: query, Variables: map[string]any{"first": invalid.first, "after": invalid.cursor}})
			if len(rejected.Errors) != 1 || rejected.Errors[0].Extensions["code"] != "CURSOR_INVALID" {
				t.Fatalf("changed cursor request = %+v", rejected)
			}
		})
	}
	second := decodedResponse(server.Execute(t.Context(), 2, Request{Query: query, Variables: map[string]any{"first": 2, "after": token}}))
	if len(second.Errors) != 0 {
		t.Fatalf("second page: %+v", second)
	}
	page = second.Data.(map[string]any)["page"].(map[string]any)
	if page["more"] != nil || len(page["entries"].([]map[string]any)) != 2 || !reflect.DeepEqual(callers, []int{1, 2}) {
		t.Fatalf("final envelope: %+v, callers %v", page, callers)
	}
	if take, ok := spy.reads[0].Take(); !ok || take != 3 {
		t.Fatalf("first request take = %d, %t", take, ok)
	}
	if _, ok := spy.reads[1].Seek(); !ok {
		t.Fatal("resumed read did not receive a typed keyset")
	}
}
