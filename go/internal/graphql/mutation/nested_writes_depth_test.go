package mutation

import (
	"errors"
	"testing"

	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

type commentIDs struct {
	comment                compilerir.ModelID
	id, body, post, thread compilerir.FieldID
	key                    compilerir.KeyID
	relation               compilerir.RelationID
}

func commentedCompilation(threadLevel compilerir.NestedWriteLevel) (compilerir.CompilationIR, mutationIDs, commentIDs) {
	compilation, ids := mutationCompilation()
	comments := commentIDs{
		comment: compilerir.ModelID(hexID(30)), id: compilerir.FieldID(hexID(31)), body: compilerir.FieldID(hexID(32)),
		post: compilerir.FieldID(hexID(33)), thread: compilerir.FieldID(hexID(34)), key: compilerir.KeyID(hexID(35)), relation: compilerir.RelationID(hexID(36)),
	}
	intType := compilerir.LogicalTypeIR{Kind: compilerir.TypeInt32}
	stringType := compilerir.LogicalTypeIR{Kind: compilerir.TypeString}
	compilation.Model.Models = append(compilation.Model.Models, compilerir.ModelDeclIR{
		ID: comments.comment, Go: compilerir.GoNamedTypeIR{Name: "Comment"},
		Fields: []compilerir.FieldIR{
			scalarField(comments.id, "ID", intType, false), scalarField(comments.body, "Body", stringType, false),
			{ID: comments.post, GoName: "Post", Kind: compilerir.FieldRelation, Relation: &compilerir.RelationFieldIR{RelationID: comments.relation, Role: compilerir.RelationSource, Kind: compilerir.RelationBelongsTo}},
		},
		PrimaryKey: &compilerir.KeyIR{ID: comments.key, Kind: compilerir.KeyPrimary, Fields: []compilerir.FieldID{comments.id}},
	})
	compilation.Model.Relations = append(compilation.Model.Relations, compilerir.RelationIR{ID: comments.relation, SourceModel: comments.comment, TargetModel: ids.post, SourceField: comments.post, InverseField: ptrFieldID(comments.thread), Cardinality: compilerir.RelationMany})
	visible := []compilerir.FieldMode{compilerir.ModeVisible}
	compilation.Contract.Models = append(compilation.Contract.Models, compilerir.ModelContractIR{
		ModelID: comments.comment, GraphQLName: "Comment", Exposed: true,
		Fields: []compilerir.FieldContractIR{
			{FieldID: comments.id, GraphQLName: "id", Modes: visible}, {FieldID: comments.body, GraphQLName: "body", Modes: visible},
			{FieldID: comments.post, GraphQLName: "post", Modes: visible, NestedWrites: compilerir.NestedWrite},
		},
		Selectors: []compilerir.SelectorContractIR{{KeyID: comments.key, Kind: compilerir.KeyPrimary, Name: "id", Fields: []compilerir.FieldID{comments.id}}},
	})
	for index := range compilation.Model.Models {
		if compilation.Model.Models[index].ID == ids.post {
			compilation.Model.Models[index].Fields = append(compilation.Model.Models[index].Fields, compilerir.FieldIR{ID: comments.thread, GoName: "Comments", Kind: compilerir.FieldRelation, Relation: &compilerir.RelationFieldIR{RelationID: comments.relation, Role: compilerir.RelationInverse, Kind: compilerir.RelationHasMany}})
		}
	}
	for index := range compilation.Contract.Models {
		if compilation.Contract.Models[index].ModelID == ids.post {
			compilation.Contract.Models[index].Fields = append(compilation.Contract.Models[index].Fields, compilerir.FieldContractIR{FieldID: comments.thread, GraphQLName: "comments", Modes: visible, NestedWrites: threadLevel})
		}
	}
	return compilation, ids, comments
}

func commentedBinder(t *testing.T, threadLevel compilerir.NestedWriteLevel) (*MapBinder, mutationIDs) {
	t.Helper()
	compilation, ids, _ := commentedCompilation(threadLevel)
	binder, err := NewMapBinder(compilation, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return binder, ids
}

func assertFieldUnavailable(t *testing.T, name string, err error, argument string) {
	t.Helper()
	var typed *compileerr.Error
	if !errors.As(err, &typed) || typed.Kind() != compileerr.KindFieldUnavailable || typed.Argument() != argument {
		t.Fatalf("%s: error = %v, want an unavailable input at %s", name, err, argument)
	}
}

func TestMapBinderAppliesTheChildRelationLevelInsideAWriteLevelParent(t *testing.T) {
	newPost := object("id", int32(2), "title", "post", "comments", object("create", []any{object("id", int32(3), "body", "forged")}))
	cases := []struct {
		name      string
		arguments map[string]any
		argument  string
	}{
		{"nested create", object("where", object("id", int32(1)), "data", object("posts", object("create", []any{newPost}))), "data.posts.create[0].comments"},
		{"connectOrCreate create branch", object("where", object("id", int32(1)), "data", object("posts", object("connectOrCreate", []any{object("where", object("id", int32(2)), "create", newPost)}))), "data.posts.connectOrCreate[0].create.comments"},
	}
	for _, test := range cases {
		open, ids := commentedBinder(t, compilerir.NestedWrite)
		if _, err := open.LowerValues(Update, ids.user, test.arguments, nil); err != nil {
			t.Fatalf("%s with comments at nested=write: %v", test.name, err)
		}
		closed, ids := commentedBinder(t, compilerir.NestedNone)
		_, err := closed.LowerValues(Update, ids.user, test.arguments, nil)
		assertFieldUnavailable(t, test.name, err, test.argument)
	}
}

func TestMapBinderCustomInputRefusesAWithheldNestedWrite(t *testing.T) {
	binder, ids := nestedLevelBinder(t, mutationIDsPosts(t), compilerir.NestedNone)
	_, err := binder.CustomInput(UpdateInput, ids.user, object("posts", object("create", []any{object("id", int32(2), "title", "forged")})))
	assertFieldUnavailable(t, "custom input", err, "posts")
}

func TestMapBinderRefusesASystemRelationFromClientsAtEveryLevel(t *testing.T) {
	compilation, ids := mutationCompilation()
	for index := range compilation.Contract.Models {
		for field := range compilation.Contract.Models[index].Fields {
			if compilation.Contract.Models[index].Fields[field].FieldID == ids.posts {
				compilation.Contract.Models[index].Fields[field].Modes = []compilerir.FieldMode{compilerir.ModeVisible, compilerir.ModeSystem}
			}
		}
	}
	binder, err := NewMapBinder(compilation, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = binder.LowerValues(Update, ids.user, object("where", object("id", int32(1)), "data", object("posts", object("connect", []any{object("id", int32(2))}))), nil)
	assertFieldUnavailable(t, "system relation", err, "data.posts")
}

func TestMapBinderRefusesWhatAStaleSchemaStillOffers(t *testing.T) {
	staleRequest := object("where", object("id", int32(1)), "data", object("posts", object("upsert", []any{object("where", object("id", int32(2)), "create", object("id", int32(2), "title", "t"), "update", object("title", object("set", "u")))})))
	stale, ids := nestedLevelBinder(t, mutationIDsPosts(t), compilerir.NestedWrite)
	if _, err := stale.LowerValues(Update, ids.user, staleRequest, nil); err != nil {
		t.Fatalf("the write-level contract that rendered the stale schema refuses its own upsert: %v", err)
	}
	current, ids := nestedLevelBinder(t, mutationIDsPosts(t), compilerir.NestedConnect)
	_, err := current.LowerValues(Update, ids.user, staleRequest, nil)
	assertFieldUnavailable(t, "stale upsert", err, "data.posts.upsert")
}
