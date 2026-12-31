package catalog

import (
	"reflect"
	"strings"
	"testing"
)

func TestDocumentFlatResponse(t *testing.T) {
	const schema = `
		type Query {
			"Return the signed-in person."
			currentPerson: Person!
			otherPerson: Person
			people: [Person!]!
			status: String!
		}
		"The signed-in person."
		type Person {
			"The stable person identifier."
			id: ID!
			"The person's display name."
			displayName: String!
		}
		type Mutation { updatePerson: Person! }
	`
	const query = `query CurrentPerson { current_person: currentPerson { id displayName } }`
	wrapped, err := CompileDocument(schema, Document{OperationName: "CurrentPerson", Source: query}, nil)
	if err != nil {
		t.Fatal(err)
	}
	flat, err := CompileDocument(schema, Document{OperationName: "CurrentPerson", Source: query, FlatResponse: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := wrapped.OutputSchema["properties"].(map[string]JSONSchema)["current_person"]
	if wrapped.FlatRoot != "" || flat.FlatRoot != "current_person" ||
		!reflect.DeepEqual(flat.OutputSchema, want) ||
		!reflect.DeepEqual(flat.InputSchema, wrapped.InputSchema) ||
		flat.Description != wrapped.Description {
		t.Fatalf("wrapped = %#v; flat = %#v", wrapped, flat)
	}
	mutation, err := CompileDocument(schema, Document{
		OperationName: "UpdatePerson", Source: `mutation UpdatePerson { current_person: updatePerson { id displayName } }`,
		FlatResponse: true, JSONWire: true,
	}, nil)
	if err != nil || mutation.FlatRoot != "current_person" {
		t.Fatalf("flat mutation = %#v, %v", mutation, err)
	}
	for name, query := range map[string]string{
		"multiple roots": `query CurrentPerson { currentPerson { id } otherPerson { id } }`,
		"conditional":    `query CurrentPerson($show: Boolean!) { currentPerson @include(if: $show) { id } }`,
		"nullable":       `query CurrentPerson { otherPerson { id } }`,
		"list":           `query CurrentPerson { people { id } }`,
		"scalar":         `query CurrentPerson { status }`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CompileDocument(schema, Document{OperationName: "CurrentPerson", Source: query, FlatResponse: true}, nil)
			if err == nil || !strings.Contains(err.Error(), "a flat response requires one unconditional non-null object root") {
				t.Fatalf("compile error = %v", err)
			}
		})
	}
}
