package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
)

type versionedNestedRefusalFixture struct {
	mutationVocabularyFixture
	probe  *optimisticConcurrencyNestedHookProbe
	counts *mutationBoundaryCounts
	caller *Caller[mutationResultPrincipal, mutationResultActor]
}

func openVersionedNestedRefusalFixture(t *testing.T) versionedNestedRefusalFixture {
	t.Helper()
	ctx := context.Background()
	database, counts := openMutationBoundarySQLite(t)
	schema := schematest.NewOptimisticConcurrency(t)
	if err := testproviders.SQLite().ApplyInitial(ctx, database, schema.SQLite); err != nil {
		t.Fatal(err)
	}
	probe := &optimisticConcurrencyNestedHookProbe{}
	fixture := openOptimisticConcurrencyNestedFixture(t, database, schema, probe)
	seedOptimisticConcurrencyNestedRows(t, fixture)
	return versionedNestedRefusalFixture{
		mutationVocabularyFixture: fixture, probe: probe, counts: counts,
		caller: mustMutationResultCaller(t, fixture.mutationResultFixture),
	}
}

func (fixture versionedNestedRefusalFixture) post() golem.MutationTarget[mutationResultPost] {
	return golem.GeneratedUniqueSelectorValue[mutationResultPost](fixture.schema.Post, fixture.schema.PostKey,
		golem.GeneratedSelectorComponent(fixture.schema.PostID, golem.UUID{15: 11}))
}

func (fixture versionedNestedRefusalFixture) connectAuthor() golem.NestedValue[mutationResultPost] {
	bob := golem.GeneratedUniqueSelectorValue[mutationResultUser](fixture.schema.User, fixture.schema.UserKey,
		golem.GeneratedSelectorComponent(fixture.schema.UserID, golem.UUID{15: 2}))
	return golem.GeneratedNestedConnect[mutationResultPost, mutationResultUser](fixture.schema.Post, fixture.schema.PostAuthor, fixture.schema.Authorship, fixture.schema.User, bob)
}

func (fixture versionedNestedRefusalFixture) updateWithRelation() golem.UpdateInput[mutationResultPost] {
	return golem.GeneratedUpdateInput[mutationResultPost](fixture.schema.Post, fixture.connectAuthor())
}

func (fixture versionedNestedRefusalFixture) createWithRelation(t testing.TB) golem.CreateInput[mutationResultPost] {
	decimal := optimisticConcurrencyNestedDecimal(t, "1.25")
	return golem.GeneratedCreateInput[mutationResultPost](fixture.schema.Post,
		golem.GeneratedCreateFieldValue(fixture.schema.Post, fixture.postID, golem.UUID{15: 12}),
		golem.GeneratedCreateFieldValue(fixture.schema.Post, fixture.title, "created"),
		golem.GeneratedCreateFieldValue(fixture.schema.Post, golem.GeneratedEqualField[mutationResultPost, golem.Decimal](fixture.schema.PostDecimal), decimal),
		fixture.connectAuthor())
}

func (fixture versionedNestedRefusalFixture) assertRefusedBeforeWork(t testing.TB, err error, reason string) {
	t.Helper()
	var failure *golem.Error
	if !errors.As(err, &failure) || failure.Code != golem.CodeBadUserInput || failure.Message != "mutation request is invalid" {
		t.Fatalf("versioned nested refusal=%#v err=%v", failure, err)
	}
	if !optimisticConcurrencyNestedErrorContains(err, reason) {
		t.Fatalf("versioned nested refusal lacks %q: %v", reason, err)
	}
	fixture.probe.assertNoHooks(t)
	assertOptimisticConcurrencyNestedNoSQL(t, fixture.counts)
	assertOptimisticConcurrencyNestedState(t, fixture.mutationVocabularyFixture, 0)
}

const (
	versionedNestedUpdateReason = "versioned nested mutation requires an expectation for every written row"
	versionedNestedUpsertReason = "versioned nested upsert requires an expectation for every written row"
)

func TestVersionedUpdateRefusesNestedRelationWritesBeforeAnyWork(t *testing.T) {
	ctx := context.Background()
	fixture := openVersionedNestedRefusalFixture(t)
	schema := fixture.schema
	bob := golem.GeneratedUniqueSelectorValue[mutationResultUser](schema.User, schema.UserKey,
		golem.GeneratedSelectorComponent(schema.UserID, golem.UUID{15: 2}))
	operations := []struct {
		name  string
		value golem.NestedUpdateValue[mutationResultPost]
	}{
		{"connect", fixture.connectAuthor()},
		{"set", golem.GeneratedNestedSet[mutationResultPost, mutationResultUser](schema.Post, schema.PostAuthor, schema.Authorship, schema.User, bob)},
		{"disconnect", golem.GeneratedNestedDisconnectOne[mutationResultPost, mutationResultUser](schema.Post, schema.PostAuthor, schema.Authorship, schema.User)},
	}
	for _, operation := range operations {
		operation := operation
		for _, stance := range []string{"caller", "system"} {
			stance := stance
			t.Run(operation.name+"-"+stance, func(t *testing.T) {
				fixture.probe.reset()
				fixture.counts.reset()
				input := golem.GeneratedUpdateInput[mutationResultPost](schema.Post, operation.value)
				var err error
				if stance == "caller" {
					_, err = CallerUpdateVersioned(ctx, fixture.caller, fixture.postDescriptor, fixture.post(), golem.ExpectVersion(1), input)
				} else {
					_, err = SystemUpdateVersioned(ctx, fixture.app.System(), fixture.postDescriptor, fixture.post(), golem.ExpectVersion(1), input)
				}
				fixture.assertRefusedBeforeWork(t, err, versionedNestedUpdateReason)
			})
		}
	}
}

func TestVersionedUpsertRefusesNestedRelationWritesBeforeAnyWork(t *testing.T) {
	ctx := context.Background()
	fixture := openVersionedNestedRefusalFixture(t)
	createWithRelation := fixture.createWithRelation(t)
	cases := []struct {
		name   string
		create golem.CreateInput[mutationResultPost]
		update golem.UpdateInput[mutationResultPost]
	}{
		{"relation-in-update", fixture.createPost(12, golem.UUID{15: 1}, "created"), fixture.updateWithRelation()},
		{"relation-in-create", createWithRelation, fixture.updateTitle("unused")},
	}
	for _, test := range cases {
		test := test
		for _, expectation := range []struct {
			name  string
			value golem.ConcurrencyExpectation
		}{{"absent", golem.ExpectAbsent()}, {"existing", golem.ExpectExisting(1)}} {
			expectation := expectation
			for _, stance := range []string{"caller", "system"} {
				stance := stance
				t.Run(test.name+"-"+expectation.name+"-"+stance, func(t *testing.T) {
					fixture.probe.reset()
					fixture.counts.reset()
					var err error
					if stance == "caller" {
						_, err = CallerUpsertVersioned(ctx, fixture.caller, fixture.postDescriptor, fixture.post(), expectation.value, test.create, test.update)
					} else {
						_, err = SystemUpsertVersioned(ctx, fixture.app.System(), fixture.postDescriptor, fixture.post(), expectation.value, test.create, test.update)
					}
					fixture.assertRefusedBeforeWork(t, err, versionedNestedUpsertReason)
				})
			}
		}
	}
}

func TestVersionedFrozenGraphQLRequestsRefuseNestedRelationWritesBeforeAnyWork(t *testing.T) {
	ctx := context.Background()
	fixture := openVersionedNestedRefusalFixture(t)
	schema := fixture.schema
	projection, err := golem.RuntimeFreezeReadRequest(golem.RuntimeReadRequestInput{
		Operation: golem.ReadFindMany, Model: schema.Post,
		Selection:  []golem.RuntimeReadSelectionInput{{Kind: golem.RuntimeReadScalar, Field: schema.PostTitle}},
		Projection: golem.ProjectionSelect,
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := golem.RuntimeFreezeMutationTarget(fixture.post())
	if err != nil {
		t.Fatal(err)
	}
	withRelation, err := golem.RuntimeFreezeUpdateInput(fixture.updateWithRelation())
	if err != nil {
		t.Fatal(err)
	}
	plainUpdate, err := golem.RuntimeFreezeUpdateInput(fixture.updateTitle("unused"))
	if err != nil {
		t.Fatal(err)
	}
	createWithRelation, err := golem.RuntimeFreezeCreateInput(fixture.createWithRelation(t))
	if err != nil {
		t.Fatal(err)
	}
	plainCreate, err := golem.RuntimeFreezeCreateInput(fixture.createPost(12, golem.UUID{15: 1}, "created"))
	if err != nil {
		t.Fatal(err)
	}
	execution, err := NewCallerMutationExecution(fixture.caller, CallerMutationModel[mutationResultPrincipal, mutationResultActor](fixture.postDescriptor))
	if err != nil {
		t.Fatal(err)
	}
	existing, absent := golem.ExpectVersion(1), golem.ExpectAbsent()
	cases := []struct {
		name    string
		request golem.RuntimeVersionedMutationRequestInput
		reason  string
	}{
		{"update", golem.RuntimeVersionedMutationRequestInput{
			Request:         golem.RuntimeMutationRequestInput{Operation: golem.RuntimeMutationUpdate, Model: schema.Post, Target: &target, Input: &withRelation, Projection: &projection},
			ExistingVersion: &existing}, versionedNestedUpdateReason},
		{"upsert-relation-in-update", golem.RuntimeVersionedMutationRequestInput{
			Request:                golem.RuntimeMutationRequestInput{Operation: golem.RuntimeMutationUpsert, Model: schema.Post, Target: &target, Create: &plainCreate, Update: &withRelation, Projection: &projection},
			ConcurrencyExpectation: &absent}, versionedNestedUpsertReason},
		{"upsert-relation-in-create", golem.RuntimeVersionedMutationRequestInput{
			Request:                golem.RuntimeMutationRequestInput{Operation: golem.RuntimeMutationUpsert, Model: schema.Post, Target: &target, Create: &createWithRelation, Update: &plainUpdate, Projection: &projection},
			ConcurrencyExpectation: &absent}, versionedNestedUpsertReason},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			fixture.probe.reset()
			fixture.counts.reset()
			request, err := golem.RuntimeFreezeVersionedMutationRequest(test.request)
			if err != nil {
				t.Fatal(err)
			}
			_, err = execution.ExecuteFrozenMutation(ctx, request)
			fixture.assertRefusedBeforeWork(t, err, test.reason)
		})
	}
}

func TestVersionedBeforeHookCannotInjectNestedRelationWrites(t *testing.T) {
	ctx := context.Background()
	fixture := openVersionedNestedRefusalFixture(t)
	fixture.probe.reset()
	fixture.probe.injectVersioned.Store(true)
	_, err := CallerUpdateVersioned(ctx, fixture.caller, fixture.postDescriptor, fixture.post(), golem.ExpectVersion(1), fixture.updateTitle("must-not-update"))
	if !optimisticConcurrencyNestedErrorContains(err, versionedNestedUpdateReason) {
		t.Fatalf("hook injection refusal lacks its reason: %v", err)
	}
	if before := fixture.probe.versionedBefore.Load(); before != 1 {
		t.Fatalf("versioned before hook calls=%d want=1", before)
	}
	if after, commit := fixture.probe.versionedAfter.Load(), fixture.probe.versionedCommit.Load(); after != 0 || commit != 0 {
		t.Fatalf("hook injection ran post-write hooks: after=%d afterCommit=%d", after, commit)
	}
	assertOptimisticConcurrencyNestedState(t, fixture.mutationVocabularyFixture, 0)
}
