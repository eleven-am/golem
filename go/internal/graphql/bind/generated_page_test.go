package bind

import (
	"slices"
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
