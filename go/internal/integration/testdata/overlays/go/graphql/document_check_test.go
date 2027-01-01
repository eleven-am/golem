package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func documentTestChecker(t *testing.T, limits Limits) *DocumentChecker {
	t.Helper()
	checker, err := NewDocumentChecker(DocumentCheckConfig{
		SDL: listBoundsSDL, Limits: limits,
		ListBounds:          boundsExecutor{bounds: listBoundsTable}.ListBounds(),
		ContractFingerprint: golem.SchemaDigest{1},
	})
	if err != nil {
		t.Fatal(err)
	}
	return checker
}

func TestDocumentCheckReportsAcceptedAndRejectedCosts(t *testing.T) {
	checker := documentTestChecker(t, Limits{MaxComplexity: 10})
	for _, test := range []struct {
		query string
		cost  int
		ok    bool
	}{
		{`{ users(take: 2) { id } }`, 3, true},
		{`{ users(take: 2) { id collections(take: 3) { id } } }`, 11, false},
	} {
		report := checker.Check(Request{Query: test.query})
		if report.Cost == nil || *report.Cost != test.cost || report.MaxComplexity != 10 || report.OK() != test.ok {
			t.Fatalf("query=%s report=%+v", test.query, report)
		}
		if !test.ok && (len(report.Errors) != 1 || report.Errors[0].Extensions["code"] != "QUERY_LIMIT_EXCEEDED") {
			t.Fatalf("unexpected refusal: %+v", report.Errors)
		}
	}
}

func TestDocumentCheckPreservesVariableAndDirectiveSemantics(t *testing.T) {
	checker := documentTestChecker(t, Limits{})
	query := `query Cases($take: Int! = 3, $skip: Boolean! = false) { users(take: $take) @skip(if: $skip) { ...Identity } } fragment Identity on User { id }`
	for _, test := range []struct {
		variables map[string]any
		cost      int
	}{
		{nil, 4},
		{map[string]any{"take": -5}, 6},
		{map[string]any{"skip": true}, 0},
	} {
		report := checker.Check(Request{Query: query, Variables: test.variables})
		if !report.OK() || report.Cost == nil || *report.Cost != test.cost {
			t.Fatalf("variables=%v report=%+v", test.variables, report)
		}
	}
	invalid := checker.Check(Request{Query: `query Missing($take: Int!) { users(take: $take) { id } }`})
	if invalid.OK() || invalid.Cost != nil || len(invalid.Errors) == 0 {
		t.Fatalf("missing required variable received a successful or fabricated cost: %+v", invalid)
	}
}

func TestDocumentCheckRoundTripsPolicyAndRejectsMismatchedContracts(t *testing.T) {
	checker := documentTestChecker(t, Limits{MaxComplexity: 17})
	encoded, err := json.Marshal(checker.Profile())
	if err != nil {
		t.Fatal(err)
	}
	profile, err := ParseDocumentCheckProfile(encoded)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := NewDocumentCheckerFromProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	request := Request{Query: `{ groups(by: ["a"], take: 3) { key } }`}
	if before, after := checker.Check(request), restored.Check(request); !reflect.DeepEqual(before, after) {
		t.Fatalf("profile changed checking semantics: before=%+v after=%+v", before, after)
	}
	batch := DocumentCheckBatch{FormatVersion: 1, Contract: (golem.SchemaDigest{1}).String(), Cases: []DocumentCheckCase{{Name: "groups/read", Query: request.Query}}}
	report, err := restored.CheckBatch(batch)
	if err != nil || !report.OK() || len(report.Cases) != 1 || report.Cases[0].Name != "groups/read" {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	batch.Contract = (golem.SchemaDigest{2}).String()
	if _, err := restored.CheckBatch(batch); err == nil {
		t.Fatal("mismatched client contract was accepted")
	}
	if _, err := ParseDocumentCheckProfile([]byte(strings.Replace(string(encoded), `"formatVersion":1`, `"formatVersion":99`, 1))); err == nil {
		t.Fatal("unknown checking profile was accepted")
	}
}

type documentExecutionSpy struct{ calls int }

func (spy *documentExecutionSpy) Execute(context.Context, int, Operation) Response {
	spy.calls++
	return Response{Data: map[string]any{}}
}

func (*documentExecutionSpy) ListBounds() ListBounds {
	return boundsExecutor{bounds: listBoundsTable}.ListBounds()
}

func TestDocumentCheckAndServerUseTheSameAdmissionRules(t *testing.T) {
	limits := Limits{MaxComplexity: 10}
	checker := documentTestChecker(t, limits)
	spy := &documentExecutionSpy{}
	server, err := NewServer(listBoundsSDL, Config[int]{
		Limits:               limits,
		PrincipalFromContext: func(context.Context) (int, bool) { return 1, true },
		ReportInternalError:  func(_ context.Context, err error) { t.Error(err) },
	}, spy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })
	for _, request := range []Request{
		{Query: `{ users(take: 2) { id collections(take: 3) { id } } }`},
		{Query: `query Missing($take: Int!) { users(take: $take) { id } }`},
		{Query: `{ unknown }`},
	} {
		checked := checker.Check(request)
		response := server.Execute(context.Background(), 1, request)
		if !reflect.DeepEqual(checked.Errors, response.Errors) {
			t.Fatalf("request=%s checker=%+v server=%+v", request.Query, checked.Errors, response.Errors)
		}
	}
	if spy.calls != 0 {
		t.Fatalf("validation invoked the executor %d times", spy.calls)
	}
}

func TestDocumentCheckUsesGeneratedComputedBoundsWithoutOpeningAnApplication(t *testing.T) {
	compilation, _ := generatedTestCompilation(t)
	for index := range compilation.Contract.Models {
		model := &compilation.Contract.Models[index]
		if model.GraphQLName == "Post" {
			model.Computed = append(model.Computed, compilerir.ComputedFieldContractIR{
				ExtensionID: compilerir.ExtensionID("00000000000000000000000000000abc"),
				Name:        "related",
				Result: compilerir.GraphQLTypeIR{Kind: compilerir.GraphQLTypeList, MaxItems: 100,
					Element: &compilerir.GraphQLTypeIR{Kind: compilerir.GraphQLTypeModel, Name: "Post"}},
			})
		}
	}
	checker, err := NewGeneratedDocumentChecker(GeneratedDocumentCheckConfig{
		Bundle: generatedTestBundle(t, compilation), Limits: Limits{MaxComplexity: 1000},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(Request{Query: `{ posts(first: 20) { items { id related { id } } } }`})
	if result.OK() || result.Cost == nil || *result.Cost != 2042 {
		t.Fatalf("generated computed maximum was not counted: %+v", result)
	}
}

func TestDocumentCheckPreservesSaturatingCosts(t *testing.T) {
	checker, err := NewDocumentChecker(DocumentCheckConfig{
		SDL:                 "type Query { nodes: [Node!]! } type Node { children: [Node!]! id: Int! }",
		ListBounds:          NewListBounds(map[string]int{"Query.nodes": math.MaxInt, "Node.children": math.MaxInt}),
		ContractFingerprint: golem.SchemaDigest{1},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(Request{Query: "{ nodes { children { id } } }"})
	if result.OK() || result.Cost == nil || *result.Cost != math.MaxInt {
		t.Fatalf("saturated cost became an accepted or unknown value: %+v", result)
	}
}

func TestDocumentCheckRejectsIncompleteProfilesAndBatches(t *testing.T) {
	checker := documentTestChecker(t, Limits{})
	encoded, err := json.Marshal(checker.Profile())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"limits", "introspection", "listBounds"} {
		var profile map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &profile); err != nil {
			t.Fatal(err)
		}
		delete(profile, field)
		partial, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseDocumentCheckProfile(partial); err == nil {
			t.Fatalf("profile without %s was accepted", field)
		}
	}
	if _, err := ParseDocumentCheckProfile(append(encoded, []byte("{}")...)); err == nil {
		t.Fatal("multiple profile values were accepted")
	}
	var partial map[string]any
	if err := json.Unmarshal(encoded, &partial); err != nil {
		t.Fatal(err)
	}
	first := partial["listBounds"].([]any)[0].(map[string]any)
	delete(first, "takeBounded")
	missingFlag, err := json.Marshal(partial)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseDocumentCheckProfile(missingFlag); err == nil {
		t.Fatal("profile with unknown list narrowing policy was accepted")
	}
	if _, err := ParseDocumentCheckBatch(bytes.Repeat([]byte(" "), DocumentCheckMaxBytes+1)); err == nil {
		t.Fatal("unbounded batch JSON was accepted")
	}
	base := DocumentCheckBatch{FormatVersion: 1, Contract: (golem.SchemaDigest{1}).String()}
	for _, cases := range [][]DocumentCheckCase{
		nil,
		{{Name: "same", Query: "{ tags }"}, {Name: "same", Query: "{ tags }"}},
		make([]DocumentCheckCase, documentCheckMaxCases+1),
	} {
		base.Cases = cases
		if _, err := checker.CheckBatch(base); err == nil {
			t.Fatal("empty, ambiguous or excessive case batch was accepted")
		}
	}
}
