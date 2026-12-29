package projection

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestCompileModelProjectionKeepsAuthoredOrderAndExpandsAll(t *testing.T) {
	compilation := projectionFixture()
	selections := []ModelSelection{
		{Field: "note.author", Children: []ModelSelection{{All: true, Except: []ir.FieldID{"person.email"}}}},
		{All: true, Except: []ir.FieldID{"note.secret"}},
	}
	want := []string{"author", "author.id", "author.displayName", "id", "wire_title", "state"}
	for range 2 {
		result, err := CompileModelProjection(compilation, "note", selections, nil)
		if got := projectionPaths("", result); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("selection paths = %v, %v, want %v", got, err, want)
		}
		slices.Reverse(compilation.Model.Models)
		slices.Reverse(compilation.Contract.Models)
		for index := range compilation.Model.Models {
			slices.Reverse(compilation.Model.Models[index].Fields)
		}
	}
}

func TestCompileModelProjectionSelectsEntireAuthorAndExplicitOrganization(t *testing.T) {
	compilation := projectionFixture()
	organization := ir.ModelDeclIR{ID: "organization", Fields: []ir.FieldIR{
		{ID: "organization.name", GoName: "Name", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{}},
	}}
	compilation.Model.Models = append(compilation.Model.Models, organization)
	compilation.Contract.Models = append(compilation.Contract.Models, ir.ModelContractIR{
		ModelID: organization.ID, GraphQLName: "Organization",
		Fields: []ir.FieldContractIR{{FieldID: "organization.name", GraphQLName: "name"}},
	})
	compilation.Model.Models[1].Fields = append(compilation.Model.Models[1].Fields, ir.FieldIR{
		ID: "person.organization", Kind: ir.FieldRelation,
		Relation: &ir.RelationFieldIR{RelationID: "organization", Role: ir.RelationSource, Kind: ir.RelationBelongsTo},
	})
	compilation.Contract.Models[1].Fields = append(compilation.Contract.Models[1].Fields,
		ir.FieldContractIR{FieldID: "person.organization", GraphQLName: "organization"})
	compilation.Model.Relations = append(compilation.Model.Relations, ir.RelationIR{
		ID: "organization", SourceModel: "person", SourceField: "person.organization", TargetModel: "organization",
	})
	selection, err := CompileModelProjection(compilation, "note", []ModelSelection{
		{Field: "note.author", Children: []ModelSelection{
			{All: true}, {Field: "person.organization", Children: []ModelSelection{{Field: "organization.name"}}},
		}},
	}, nil)
	want := []string{"author", "author.id", "author.displayName", "author.email", "author.organization", "author.organization.name"}
	if got := projectionPaths("", selection); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("nested author projection = %v, %v, want %v", got, err, want)
	}
}

func TestCompileModelProjectionShowsGrowthOnlyForExpandedSelections(t *testing.T) {
	compilation := projectionFixture()
	explicit := []ModelSelection{{Field: "note.id"}, {Field: "note.title"}}
	cases := []struct {
		name      string
		selection []ModelSelection
		grows     bool
	}{
		{name: "default", grows: true},
		{name: "all", selection: []ModelSelection{{All: true}}, grows: true},
		{name: "fixed", selection: explicit},
	}
	before := make(map[string][]string, len(cases))
	for _, test := range cases {
		selection, err := CompileModelProjection(compilation, "note", nil, test.selection)
		if err != nil {
			t.Fatalf("%s before growth: %v", test.name, err)
		}
		before[test.name] = projectionPaths("", selection)
	}
	for i := range compilation.Model.Models {
		if compilation.Model.Models[i].ID == "note" {
			compilation.Model.Models[i].Fields = append(compilation.Model.Models[i].Fields,
				ir.FieldIR{ID: "note.summary", GoName: "Summary", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{}, DeclarationOrder: 100})
		}
	}
	for i := range compilation.Contract.Models {
		if compilation.Contract.Models[i].ModelID == "note" {
			compilation.Contract.Models[i].Fields = append(compilation.Contract.Models[i].Fields,
				ir.FieldContractIR{FieldID: "note.summary", GraphQLName: "summary"})
		}
	}
	for _, test := range cases {
		selection, err := CompileModelProjection(compilation, "note", nil, test.selection)
		want := before[test.name]
		if test.grows {
			want = append(want, "summary")
		}
		if got := projectionPaths("", selection); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s after growth = %v, %v, want %v", test.name, got, err, want)
		}
	}
}

func TestCompileModelProjectionPreservesDefaultExclusionsOnOverride(t *testing.T) {
	compilation := projectionFixture()
	defaults := []ModelSelection{
		{All: true, Except: []ir.FieldID{"note.secret"}},
		{Field: "note.author", Children: []ModelSelection{{All: true, Except: []ir.FieldID{"person.email"}}}},
	}
	override := []ModelSelection{
		{Field: "note.author", Children: []ModelSelection{{All: true}}},
		{Field: "note.reviewer", Children: []ModelSelection{{Field: "person.email"}}},
		{Field: "note.title"},
	}
	result, err := CompileModelProjection(compilation, "note", defaults, override)
	want := []string{"author", "author.id", "author.displayName", "reviewer", "reviewer.email", "wire_title"}
	if got := projectionPaths("", result); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("override paths = %v, %v, want %v", got, err, want)
	}
	for _, override := range [][]ModelSelection{
		{{Field: "note.secret"}},
		{{Field: "note.author", Children: []ModelSelection{{Field: "person.email"}}}},
	} {
		if result, err := CompileModelProjection(compilation, "note", defaults, override); result != nil || err == nil || !strings.Contains(err.Error(), "excluded") {
			t.Fatalf("override of excluded field = %v, %v", result, err)
		}
	}
}

func TestCompileModelProjectionBoundsExplicitRelatedLists(t *testing.T) {
	compilation := projectionFixture()
	relation := ModelSelection{Field: "person.notes", Children: []ModelSelection{{Field: "note.title"}}}
	for _, test := range []struct {
		take *uint32
		want string
	}{
		{want: "3"},
		{take: projectionTake(2), want: "2"},
	} {
		relation.Take = test.take
		result, err := CompileModelProjection(compilation, "person", []ModelSelection{relation}, nil)
		if err != nil {
			t.Fatal(err)
		}
		field := result[0].(*ast.Field)
		arg := field.Arguments.ForName("take")
		if arg == nil || arg.Value.Kind != ast.IntValue || arg.Value.Raw != test.want {
			t.Fatalf("take = %#v, want %s", arg, test.want)
		}
	}
	relation.Take = projectionTake(6)
	if _, err := CompileModelProjection(compilation, "person", []ModelSelection{relation}, nil); err == nil || !strings.Contains(err.Error(), "target page limit") {
		t.Fatalf("oversized relation bound = %v", err)
	}
}

func TestCompileModelProjectionRejectsInvalidSelections(t *testing.T) {
	compilation := projectionFixture()
	for _, test := range []struct {
		name      string
		selection []ModelSelection
		want      string
	}{
		{"empty", []ModelSelection{}, "at least one readable"},
		{"other model", []ModelSelection{{Field: "person.id"}}, "another or unknown model"},
		{"private", []ModelSelection{{Field: "note.internal"}}, "not readable"},
		{"write-only", []ModelSelection{{Field: "note.write"}}, "not readable"},
		{"unbounded scalar list", []ModelSelection{{Field: "note.labels"}}, "without a declared output bound"},
		{"scalar child", []ModelSelection{{Field: "note.title", Children: []ModelSelection{{All: true}}}}, "without children"},
		{"duplicate", []ModelSelection{{Field: "note.id"}, {All: true}}, "selected more than once"},
		{"repeated all", []ModelSelection{{All: true}, {All: true}}, "repeated All"},
		{"repeated exclusion", []ModelSelection{{All: true, Except: []ir.FieldID{"note.id", "note.id"}}}, "excludes field"},
		{"ineligible exclusion", []ModelSelection{{All: true, Except: []ir.FieldID{"note.author"}}}, "not eligible for All"},
		{"relation without children", []ModelSelection{{Field: "note.author"}}, "at least one readable"},
		{"bound on to-one", []ModelSelection{{Field: "note.author", Children: []ModelSelection{{All: true}}, Take: projectionTake(1)}}, "to-one relation"},
		{"cycle", []ModelSelection{{Field: "note.author", Children: []ModelSelection{{Field: "person.notes", Children: []ModelSelection{{All: true}}}}}}, "repeats a relation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := CompileModelProjection(compilation, "note", nil, test.selection)
			if result != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid projection = %v, %v, want %q", result, err, test.want)
			}
		})
	}
}

func projectionPaths(parent string, selections ast.SelectionSet) []string {
	var result []string
	for _, selection := range selections {
		field := selection.(*ast.Field)
		path := parent + field.Name
		result = append(result, path)
		result = append(result, projectionPaths(path+".", field.SelectionSet)...)
	}
	return result
}

func projectionTake(value uint32) *uint32 { return &value }

func projectionFixture() ir.CompilationIR {
	note := ir.ModelDeclIR{ID: "note"}
	person := ir.ModelDeclIR{ID: "person"}
	noteContract := ir.ModelContractIR{ModelID: note.ID, GraphQLName: "Note", Limits: ir.LimitContractIR{DefaultPageSize: 3, MaxPageSize: 5}}
	personContract := ir.ModelContractIR{ModelID: person.ID, GraphQLName: "Person"}
	add := func(model *ir.ModelDeclIR, contract *ir.ModelContractIR, name, wire string, kind ir.FieldKind, modes ...ir.FieldMode) ir.FieldID {
		id := ir.FieldID(fmt.Sprintf("%s.%s", model.ID, name))
		field := ir.FieldIR{ID: id, GoName: name, Kind: kind, DeclarationOrder: uint32(len(model.Fields))}
		if kind != ir.FieldRelation {
			field.Scalar = &ir.ScalarFieldIR{}
		}
		model.Fields = append(model.Fields, field)
		contract.Fields = append(contract.Fields, ir.FieldContractIR{FieldID: id, GraphQLName: wire, Modes: modes})
		return id
	}
	add(&note, &noteContract, "id", "id", ir.FieldScalar)
	add(&note, &noteContract, "title", "wire_title", ir.FieldScalar)
	add(&note, &noteContract, "secret", "secret", ir.FieldScalar)
	add(&note, &noteContract, "state", "state", ir.FieldEnum)
	add(&note, &noteContract, "internal", "internal", ir.FieldScalar, ir.ModeInternal)
	add(&note, &noteContract, "write", "writeOnly", ir.FieldScalar, ir.ModeWriteOnly)
	add(&note, &noteContract, "labels", "labels", ir.FieldScalarList)
	author := add(&note, &noteContract, "author", "author", ir.FieldRelation)
	note.Fields[len(note.Fields)-1].Relation = &ir.RelationFieldIR{RelationID: "author", Role: ir.RelationSource, Kind: ir.RelationBelongsTo}
	reviewer := add(&note, &noteContract, "reviewer", "reviewer", ir.FieldRelation)
	note.Fields[len(note.Fields)-1].Relation = &ir.RelationFieldIR{RelationID: "reviewer", Role: ir.RelationSource, Kind: ir.RelationBelongsTo}
	add(&person, &personContract, "id", "id", ir.FieldScalar)
	add(&person, &personContract, "name", "displayName", ir.FieldScalar)
	add(&person, &personContract, "email", "email", ir.FieldScalar)
	notes := add(&person, &personContract, "notes", "notes", ir.FieldRelation)
	person.Fields[len(person.Fields)-1].Relation = &ir.RelationFieldIR{RelationID: "author", Role: ir.RelationInverse, Kind: ir.RelationHasMany}
	return ir.CompilationIR{
		Model: ir.ModelIR{Models: []ir.ModelDeclIR{note, person}, Relations: []ir.RelationIR{
			{ID: "author", SourceModel: note.ID, SourceField: author, TargetModel: person.ID, InverseField: &notes},
			{ID: "reviewer", SourceModel: note.ID, SourceField: reviewer, TargetModel: person.ID},
		}},
		Contract: ir.ContractIR{Models: []ir.ModelContractIR{noteContract, personContract}},
	}
}
