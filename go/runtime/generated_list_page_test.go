package runtime

import (
	"testing"

	"github.com/eleven-am/golem/go/golem"
)

func TestGeneratedPageReadGuardPreservesOrderLookaheadAndKeyProjection(t *testing.T) {
	key, other := golem.FieldID{1}, golem.FieldID{2}
	size := 3
	input := golem.RuntimeReadRequestInput{
		Operation: golem.ReadFindMany, Model: golem.ModelID{1}, Take: &size,
		OrderBy:    []golem.RuntimeReadOrderInput{{Field: key, Direction: golem.SortAscending}},
		Projection: golem.ProjectionSelect,
		Selection:  []golem.RuntimeReadSelectionInput{{Field: key, Kind: golem.RuntimeReadScalar}},
	}
	freeze := func(input golem.RuntimeReadRequestInput) golem.FrozenReadRequest {
		t.Helper()
		request, err := golem.RuntimeFreezeReadRequest(input)
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	original := freeze(input)
	if !generatedPageReadPreserved(original, original) {
		t.Fatal("an unchanged page was refused")
	}
	for name, modify := range map[string]func(*golem.RuntimeReadRequestInput){
		"order": func(input *golem.RuntimeReadRequestInput) {
			input.OrderBy = []golem.RuntimeReadOrderInput{{Field: key, Direction: golem.SortDescending}}
		},
		"lookahead": func(input *golem.RuntimeReadRequestInput) { smaller := 2; input.Take = &smaller },
		"projection": func(input *golem.RuntimeReadRequestInput) {
			input.Selection = []golem.RuntimeReadSelectionInput{{Field: other, Kind: golem.RuntimeReadScalar}}
		},
		"distinct": func(input *golem.RuntimeReadRequestInput) { input.Distinct = []golem.FieldID{key} },
	} {
		t.Run(name, func(t *testing.T) {
			transformed := input
			modify(&transformed)
			if generatedPageReadPreserved(original, freeze(transformed)) {
				t.Fatal("a hook change invalidated the page but was admitted")
			}
		})
	}
}
