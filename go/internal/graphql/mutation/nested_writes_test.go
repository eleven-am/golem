package mutation

import (
	"testing"

	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func nestedLevelBinder(t *testing.T, field compilerir.FieldID, level compilerir.NestedWriteLevel) (*MapBinder, mutationIDs) {
	t.Helper()
	compilation, ids := mutationCompilation()
	applied := false
	for modelIndex := range compilation.Contract.Models {
		for fieldIndex := range compilation.Contract.Models[modelIndex].Fields {
			if compilation.Contract.Models[modelIndex].Fields[fieldIndex].FieldID == field {
				compilation.Contract.Models[modelIndex].Fields[fieldIndex].NestedWrites = level
				applied = true
			}
		}
	}
	if !applied {
		t.Fatalf("field %s was not found in the fixture contract", field)
	}
	binder, err := NewMapBinder(compilation, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return binder, ids
}

func TestMapBinderRefusesNestedWritesTheRelationLevelWithholds(t *testing.T) {
	userWhere := object("id", int32(1))
	postWhere := object("id", int32(2))
	cases := []struct {
		name      string
		level     compilerir.NestedWriteLevel
		operation RootOperation
		arguments map[string]any
		refusal   refusal
	}{
		{
			name: "none refuses nested create", level: compilerir.NestedNone, operation: Update,
			arguments: object("where", userWhere, "data", object("posts", object("create", []any{object("id", int32(2), "title", "forged")}))),
			refusal:   refusal{"", compileerr.KindFieldUnavailable, "Input data.posts on User is not available for this operation", "data.posts"},
		},
		{
			name: "none refuses nested update", level: compilerir.NestedNone, operation: Update,
			arguments: object("where", userWhere, "data", object("posts", object("update", []any{object("where", postWhere, "data", object("title", object("set", "forged")))}))),
			refusal:   refusal{"", compileerr.KindFieldUnavailable, "Input data.posts on User is not available for this operation", "data.posts"},
		},
		{
			name: "none refuses nested delete", level: compilerir.NestedNone, operation: Update,
			arguments: object("where", userWhere, "data", object("posts", object("delete", []any{postWhere}))),
			refusal:   refusal{"", compileerr.KindFieldUnavailable, "Input data.posts on User is not available for this operation", "data.posts"},
		},
		{
			name: "none refuses nested connect", level: compilerir.NestedNone, operation: Update,
			arguments: object("where", userWhere, "data", object("posts", object("connect", []any{postWhere}))),
			refusal:   refusal{"", compileerr.KindFieldUnavailable, "Input data.posts on User is not available for this operation", "data.posts"},
		},
		{
			name: "connect refuses nested create", level: compilerir.NestedConnect, operation: Update,
			arguments: object("where", userWhere, "data", object("posts", object("create", []any{object("id", int32(2), "title", "forged")}))),
			refusal:   refusal{"", compileerr.KindFieldUnavailable, "Input data.posts.create on User is not available for this operation", "data.posts.create"},
		},
		{
			name: "connect refuses nested delete", level: compilerir.NestedConnect, operation: Update,
			arguments: object("where", userWhere, "data", object("posts", object("delete", []any{postWhere}))),
			refusal:   refusal{"", compileerr.KindFieldUnavailable, "Input data.posts.delete on User is not available for this operation", "data.posts.delete"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			binder, ids := nestedLevelBinder(t, mutationIDsPosts(t), test.level)
			_, err := binder.LowerValues(test.operation, ids.user, test.arguments, nil)
			if err == nil {
				t.Fatal("the withheld nested write was accepted")
			}
			test.refusal.name = test.name
			assertRefusal(t, err, test.refusal)
		})
	}
}

func TestMapBinderAcceptsTheActionsTheRelationLevelOffers(t *testing.T) {
	userWhere := object("id", int32(1))
	postWhere := object("id", int32(2))
	connect, ids := nestedLevelBinder(t, mutationIDsPosts(t), compilerir.NestedConnect)
	for _, action := range []string{"connect", "disconnect", "set"} {
		request, err := connect.LowerValues(Update, ids.user, object("where", userWhere, "data", object("posts", object(action, []any{postWhere}))), nil)
		if err != nil || request.input == nil || len(request.input.Relations()) != 1 {
			t.Fatalf("nested=connect %s: request=%+v err=%v", action, request, err)
		}
	}
	write, ids := nestedLevelBinder(t, mutationIDsPosts(t), compilerir.NestedWrite)
	request, err := write.LowerValues(Update, ids.user, object("where", userWhere, "data", object("posts", object("delete", []any{postWhere}))), nil)
	if err != nil || request.input == nil || len(request.input.Relations()) != 1 {
		t.Fatalf("nested=write delete: request=%+v err=%v", request, err)
	}
}

func mutationIDsPosts(t *testing.T) compilerir.FieldID {
	t.Helper()
	_, ids := mutationCompilation()
	return ids.posts
}
