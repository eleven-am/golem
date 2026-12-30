package graphql

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type mcpPageExecutor struct {
	size   int
	calls  int
	fail   bool
	mask   bool
	region string
}

func (*mcpPageExecutor) ListBounds() ListBounds {
	return NewListBounds(map[string]int{"Query.items": 3})
}

func (executor *mcpPageExecutor) Execute(_ context.Context, _ string, operation Operation) Response {
	executor.calls++
	take, _ := strconv.Atoi(fmt.Sprint(operation.Variables["take"]))
	start := 1
	if cursor, ok := operation.Variables["cursor"].(map[string]any); ok {
		key := cursor["pair"].(map[string]any)
		start, _ = strconv.Atoi(fmt.Sprint(key["number"]))
		skip, _ := strconv.Atoi(fmt.Sprint(operation.Variables["skip"]))
		start += skip
	}
	region := executor.region
	if region == "" {
		region = "west"
	}
	rows := make([]any, 0)
	for id := start; id <= executor.size && len(rows) < take; id++ {
		var number any = json.Number(strconv.Itoa(id))
		if executor.mask {
			number = nil
		}
		rows = append(rows, map[string]any{"region": region, "number": number})
	}
	result := Response{Data: map[string]any{"items": rows}}
	if executor.fail {
		result.Errors = []Error{publicError("FORBIDDEN", "not available")}
	}
	return result
}

func TestMCPPageRuntimeLookaheadAndExactCursor(t *testing.T) {
	executor := &mcpPageExecutor{}
	server, err := NewServer(`
type Query { items(take: Int!, skip: Int!, cursor: ItemKey): [Item!]! }
type Item { region: String!, number: Int }
input ItemKey { pair: Pair! }
input Pair { region: String!, number: Int! }
`, Config[string]{
		PrincipalFromContext: func(context.Context) (string, bool) { return "", false },
		ReportInternalError:  func(context.Context, error) {},
	}, executor)
	if err != nil {
		t.Fatal(err)
	}
	page := &MCPPage{Root: "items", Key: "pair", Default: 2, Maximum: 2, Fields: []MCPPageField{
		{Output: "region", Input: "region"}, {Output: "number", Input: "number"},
	}}
	document := `query Items($take: Int!, $skip: Int!, $cursor: ItemKey) { items(take: $take, skip: $skip, cursor: $cursor) { region number } }`
	runtime, err := NewMCPRuntime(nil, []MCPFixedTool{
		{Name: "list_items", OperationName: "Items", Document: document, Page: page},
		{Name: "other_items", OperationName: "Items", Document: document, Page: page},
	}, server, nil)
	if err != nil {
		t.Fatal(err)
	}
	page.Fields[0].Input = "changed"
	page.Default = 1

	ctx := context.Background()
	for _, size := range []int{0, 2, 4, 5} {
		executor.size = size
		var reached []int
		var cursor any
		for {
			vars := map[string]any{"cursor": cursor}
			response := runtime.ExecuteMCPTool(ctx, "principal", "list_items", vars)
			if len(response.Errors) != 0 {
				t.Fatal(response.Errors)
			}
			if !reflect.DeepEqual(vars, map[string]any{"cursor": cursor}) {
				t.Fatalf("caller variables mutated: %v", vars)
			}
			payload := response.Data.(map[string]any)["items"].(map[string]any)
			rows := payload["rows"].([]any)
			if len(rows) > 2 {
				t.Fatalf("lookahead escaped to caller: %v", rows)
			}
			for _, row := range rows {
				id, _ := strconv.Atoi(fmt.Sprint(row.(map[string]any)["number"]))
				reached = append(reached, id)
			}
			cursor = payload["next"]
			if cursor == nil {
				break
			}
			if len(reached) >= size {
				t.Fatal("terminal page returned a cursor")
			}
		}
		if len(reached) != size {
			t.Fatalf("size %d: reached %v", size, reached)
		}
		for index, id := range reached {
			if id != index+1 {
				t.Fatalf("size %d: duplicated or skipped a row: %v", size, reached)
			}
		}
	}

	executor.size = 3
	first := runtime.ExecuteMCPTool(ctx, "", "list_items", nil)
	cursor := first.Data.(map[string]any)["items"].(map[string]any)["next"]
	before := executor.calls
	for _, test := range []struct {
		tool string
		vars map[string]any
	}{
		{"list_items", map[string]any{"cursor": "not a token"}},
		{"other_items", map[string]any{"cursor": cursor}},
		{"list_items", map[string]any{"take": json.Number("3")}},
		{"list_items", map[string]any{"skip": 1}},
		{"list_items", map[string]any{"cursor": base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"tool":"list_items","values":{"other":2,"region":"west"}}`))}},
	} {
		got := runtime.ExecuteMCPTool(ctx, "", test.tool, test.vars)
		if len(got.Errors) != 1 || got.Errors[0].Extensions["code"] != "BAD_USER_INPUT" || executor.calls != before {
			t.Fatalf("invalid input reached execution: %+v", got)
		}
	}
	for _, test := range []struct {
		name, region string
		mask         bool
	}{
		{name: "masked selector", mask: true},
		{name: "oversized selector", region: strings.Repeat("x", maxMCPPageCursor)},
	} {
		t.Run(test.name, func(t *testing.T) {
			executor.mask, executor.region = test.mask, test.region
			executor.size = 3
			got := runtime.ExecuteMCPTool(ctx, "", "list_items", nil)
			want := Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "MCP pagination could not create a continuation cursor")}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("expected a classified error and no page data, got errors %v and data present = %t", got.Errors, got.Data != nil)
			}

			executor.size = 2
			got = runtime.ExecuteMCPTool(ctx, "", "list_items", nil)
			if len(got.Errors) != 0 {
				t.Fatal(got.Errors)
			}
			payload := got.Data.(map[string]any)["items"].(map[string]any)
			if payload["next"] != nil || len(payload["rows"].([]any)) != 2 {
				t.Fatal("terminal page did not return two rows and a null continuation")
			}
		})
	}

	executor.size, executor.region, executor.mask, executor.fail = 3, "", false, true
	got := runtime.ExecuteMCPTool(ctx, "", "list_items", nil)
	payload := got.Data.(map[string]any)["items"].(map[string]any)
	if payload["next"] != nil || len(payload["rows"].([]any)) != 2 ||
		!reflect.DeepEqual(got.Errors, []Error{publicError("FORBIDDEN", "not available")}) {
		t.Fatalf("executor error page changed: %+v", got)
	}
}

func TestMCPPageCursorPreservesIntegersAndNullRoot(t *testing.T) {
	page := MCPPage{Root: "items", Fields: []MCPPageField{{Output: "number", Input: "Number"}}}
	number := json.Number("9007199254740993")
	token := page.nextCursor("list_items", map[string]any{"number": number})
	selector, err := page.decodeCursor("list_items", token)
	if err != nil || selector["Number"] != number {
		t.Fatalf("selector=%v err=%v", selector, err)
	}
	original := Response{Data: map[string]any{"items": nil}}
	if got := page.response("list_items", 2, original); !reflect.DeepEqual(got, original) {
		t.Fatalf("nullable root changed: %+v", got)
	}
}
