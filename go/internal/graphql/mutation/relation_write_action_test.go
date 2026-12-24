package mutation

import (
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestRelationWriteActionsConvertToTheGolemMutationRelationActions(t *testing.T) {
	want := map[compilerir.RelationWriteAction]golem.MutationRelationAction{
		compilerir.RelationWriteCreate:          golem.MutationRelationCreate,
		compilerir.RelationWriteCreateMany:      golem.MutationRelationCreateMany,
		compilerir.RelationWriteConnect:         golem.MutationRelationConnect,
		compilerir.RelationWriteConnectOrCreate: golem.MutationRelationConnectOrCreate,
		compilerir.RelationWriteDisconnect:      golem.MutationRelationDisconnect,
		compilerir.RelationWriteSet:             golem.MutationRelationSet,
		compilerir.RelationWriteUpdate:          golem.MutationRelationUpdate,
		compilerir.RelationWriteUpdateMany:      golem.MutationRelationUpdateMany,
		compilerir.RelationWriteUpsert:          golem.MutationRelationUpsert,
		compilerir.RelationWriteDelete:          golem.MutationRelationDelete,
		compilerir.RelationWriteDeleteMany:      golem.MutationRelationDeleteMany,
	}
	actions := compilerir.RelationWriteActions()
	if len(actions) != len(want) {
		t.Fatalf("relation write vocabulary has %d actions, want %d", len(actions), len(want))
	}
	for _, action := range actions {
		if got := golem.MutationRelationAction(action); got != want[action] {
			t.Errorf("%s converts to golem action %d, want %d", action.GraphQLName(), got, want[action])
		}
		if got := compilerir.RelationWriteAction(want[action]); got != action {
			t.Errorf("golem action %d converts to %s, want %s", want[action], got.GraphQLName(), action.GraphQLName())
		}
	}
}
