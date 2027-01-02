package bind

import (
	"encoding/json"
	"errors"
	"slices"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/pagecontract"
	"testing"

	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

func TestGeneratedPageOrderEndsInCompletePrimaryKey(t *testing.T) {
	one, two, sort := policyir.FieldID{1}, policyir.FieldID{2}, policyir.FieldID{3}
	asc := func(field policyir.FieldID) readir.Order {
		order, err := readir.NewOrder(field, readir.Ascending)
		if err != nil {
			t.Fatal(err)
		}
		return order
	}
	desc, err := readir.NewOrder(one, readir.Descending)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		in   []readir.Order
		want []readir.Order
	}{
		{"default", nil, []readir.Order{asc(one), asc(two)}},
		{"append", []readir.Order{asc(sort)}, []readir.Order{asc(sort), asc(one), asc(two)}},
		{"explicit direction", []readir.Order{asc(sort), desc}, []readir.Order{asc(sort), desc, asc(two)}},
		{"non-key after key", []readir.Order{desc, asc(sort)}, nil},
		{"key out of sequence", []readir.Order{asc(sort), asc(two)}, nil},
		{"duplicate", []readir.Order{asc(sort), asc(sort)}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := generatedPageOrder(test.in, []policyir.FieldID{one, two})
			if test.want == nil {
				if err == nil {
					t.Fatalf("invalid order accepted: %v", got)
				}
				return
			}
			if err != nil || !slices.Equal(got, test.want) {
				t.Fatalf("order = %v, %v, want %v", got, err, test.want)
			}
		})
	}
}

func TestGeneratedPageSeekValidatesTypedPosition(t *testing.T) {
	const modelID compilerir.ModelID = "00000000000000000000000000000001"
	const key compilerir.FieldID = "00000000000000000000000000000002"
	model := compilerir.ModelDeclIR{
		ID: modelID, PrimaryKey: &compilerir.KeyIR{Fields: []compilerir.FieldID{key}},
		Fields: []compilerir.FieldIR{{ID: key, Kind: compilerir.FieldScalar, Scalar: &compilerir.ScalarFieldIR{
			Type: compilerir.LogicalTypeIR{Kind: compilerir.TypeInt64},
		}}},
	}
	contract := compilerir.ModelContractIR{
		ModelID: modelID, Exposed: true, GraphQLName: "Note",
		Fields: []compilerir.FieldContractIR{{FieldID: key, GraphQLName: "id", Modes: []compilerir.FieldMode{compilerir.ModeVisible}}},
	}
	binder, err := New(compilerir.CompilationIR{
		Model:    compilerir.ModelIR{Providers: []compilerir.Provider{compilerir.SQLite}, Models: []compilerir.ModelDeclIR{model}},
		Contract: compilerir.ContractIR{Models: []compilerir.ModelContractIR{contract}},
	}, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	page, err := binder.BindGeneratedPage(QueryInput{Operation: readir.FindMany, Model: modelID, Arguments: map[string]any{"first": 1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, position := range []string{`[true]`, `[null]`, `["9007199254740993",false]`} {
		if _, err := binder.SeekGeneratedPage(modelID, page, json.RawMessage(position)); !errors.Is(err, pagecontract.ErrInvalidKeyset) {
			t.Fatalf("position %s was not classified as invalid: %v", position, err)
		}
	}
	read, err := binder.SeekGeneratedPage(modelID, page, json.RawMessage(`["9007199254740993"]`))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := read.Seek(); !ok {
		t.Fatal("typed continuation did not produce a seek")
	}
}
