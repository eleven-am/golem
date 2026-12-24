package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
)

func TestVersionedUpdateRefusesNestedRelationWritesBeforeAnyWork(t *testing.T) {
	ctx := context.Background()
	database, counts := openMutationBoundarySQLite(t)
	schema := schematest.NewOptimisticConcurrency(t)
	if err := testproviders.SQLite().ApplyInitial(ctx, database, schema.SQLite); err != nil {
		t.Fatal(err)
	}
	probe := &optimisticConcurrencyNestedHookProbe{}
	fixture := openOptimisticConcurrencyNestedFixture(t, database, schema, probe)
	seedOptimisticConcurrencyNestedRows(t, fixture)
	caller := mustMutationResultCaller(t, fixture.mutationResultFixture)

	post := golem.GeneratedUniqueSelectorValue[mutationResultPost](schema.Post, schema.PostKey,
		golem.GeneratedSelectorComponent(schema.PostID, golem.UUID{15: 11}))
	bob := golem.GeneratedUniqueSelectorValue[mutationResultUser](schema.User, schema.UserKey,
		golem.GeneratedSelectorComponent(schema.UserID, golem.UUID{15: 2}))
	operations := []struct {
		name  string
		value golem.NestedUpdateValue[mutationResultPost]
	}{
		{"connect", golem.GeneratedNestedConnect[mutationResultPost, mutationResultUser](schema.Post, schema.PostAuthor, schema.Authorship, schema.User, bob)},
		{"set", golem.GeneratedNestedSet[mutationResultPost, mutationResultUser](schema.Post, schema.PostAuthor, schema.Authorship, schema.User, bob)},
		{"disconnect", golem.GeneratedNestedDisconnectOne[mutationResultPost, mutationResultUser](schema.Post, schema.PostAuthor, schema.Authorship, schema.User)},
	}
	for _, operation := range operations {
		operation := operation
		for _, stance := range []string{"caller", "system"} {
			stance := stance
			t.Run(operation.name+"-"+stance, func(t *testing.T) {
				probe.reset()
				counts.reset()
				input := golem.GeneratedUpdateInput[mutationResultPost](schema.Post, operation.value)
				var err error
				if stance == "caller" {
					_, err = CallerUpdateVersioned(ctx, caller, fixture.postDescriptor, post, golem.ExpectVersion(1), input)
				} else {
					_, err = SystemUpdateVersioned(ctx, fixture.app.System(), fixture.postDescriptor, post, golem.ExpectVersion(1), input)
				}
				assertVersionedNestedWriteRefusal(t, err)
				probe.assertNoHooks(t)
				assertOptimisticConcurrencyNestedNoSQL(t, counts)
				assertOptimisticConcurrencyNestedState(t, fixture, 0)
			})
		}
	}
}

func assertVersionedNestedWriteRefusal(t testing.TB, err error) {
	t.Helper()
	var failure *golem.Error
	if !errors.As(err, &failure) || failure.Code != golem.CodeBadUserInput || failure.Message != "mutation request is invalid" {
		t.Fatalf("versioned nested refusal=%#v err=%v", failure, err)
	}
	if !optimisticConcurrencyNestedErrorContains(err, "versioned nested mutation requires an expectation for every written row") {
		t.Fatalf("versioned nested refusal lacks its reason: %v", err)
	}
}
