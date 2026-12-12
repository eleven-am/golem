package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

func TestDependencyReadAfterReadyStillResyncsForEarlierPostgreSQLTransaction(t *testing.T) {
	policies := dependencyCommentPolicies()
	policies.dependencyEvidence = true
	runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
		if fixture.app.provider != policyir.ProviderPostgreSQL {
			t.Skip("PostgreSQL permits independently ordered commits")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		written := make(chan error, 1)
		commit := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- SystemTransaction(ctx, fixture.app.System(), func(tx *SystemTx[deleteEvalPrincipal, deleteEvalActor]) error {
				target := golem.GeneratedUniqueSelectorValue[deleteEvalPost](fixture.schema.Post, fixture.schema.PostKey,
					golem.GeneratedSelectorComponent(fixture.schema.PostID, deleteEvalUUID(deleteEvalPublished)))
				change := golem.GeneratedUpdateInput[deleteEvalPost](fixture.schema.Post,
					golem.GeneratedSetFieldValue(fixture.schema.Post, fixture.fields.postTitle, "private"))
				_, err := SystemTxUpdate(ctx, tx, fixture.posts, target, change)
				written <- err
				if err != nil {
					return err
				}
				select {
				case <-commit:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		select {
		case err := <-written:
			if err != nil {
				t.Fatal(err)
			}
		case err := <-done:
			t.Fatalf("transaction ended before its write: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		fixture.retitlePost(t, deleteEvalDraft, "committed while the first writer waited")
		where := golem.EventWhere(fixture.fields.commentPID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeComments(t, "alice", where, golem.EventReadAfterReady[deleteEvalComment]())
		if !fixture.liveCommentVisible(t, "alice", deleteEvalOnPub) {
			t.Fatal("the admission snapshot should not see the open transaction")
		}
		close(commit)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		startDependencyPublisher(t, fixture)
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyPendingAdmissionRetainsOnlyProvenVisibleCommits(t *testing.T) {
	writer := [16]byte{1}
	visible := mutationfact.CommitVisibility{Writer: writer, Transaction: 10}
	for _, test := range []struct {
		name        string
		beforeReady []mutationfact.CommitVisibility
		cut         *dependencyCut
		resync      bool
	}{
		{"visible", []mutationfact.CommitVisibility{visible}, &dependencyCut{through: 10}, false},
		{"open transaction", []mutationfact.CommitVisibility{visible}, &dependencyCut{through: 20, inProgress: []uint64{10}}, true},
		{"other writer instance", []mutationfact.CommitVisibility{{Writer: [16]byte{2}, Transaction: 10}}, &dependencyCut{through: 10}, true},
		{"bounded overflow", []mutationfact.CommitVisibility{visible, visible}, &dependencyCut{through: 10}, true},
		{"cut unavailable", []mutationfact.CommitVisibility{visible}, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dependents := &eventDependents{visibility: &dependencyVisibility{writer: writer, limit: 1}}
			for _, commit := range test.beforeReady {
				dependents.resyncDependency(commit)
			}
			dependents.establishDependencyCut(test.cut)
			reason, _ := events.ReasonOf(dependents.pending)
			if (reason == events.ReasonDependencyChanged) != test.resync {
				t.Fatalf("pending recovery = %v, want resync = %t", dependents.pending, test.resync)
			}
		})
	}
}

func TestDependencySQLiteVisibilityCounterRollsBackWithTransaction(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		if fixture.app.provider != policyir.ProviderSQLite {
			t.Skip("SQLite transactional counter only")
		}
		ctx := context.Background()
		before, err := captureDependencyCut(ctx, fixture.app.database, fixture.app.provider)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := fixture.app.database.BeginTxx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		reserved, err := reserveDependencyTransaction(ctx, tx, fixture.app.provider)
		if err != nil || before.includes(reserved) {
			t.Fatalf("transaction marker %d at previous cut %+v: %v", reserved, before, err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		after, err := captureDependencyCut(ctx, fixture.app.database, fixture.app.provider)
		if err != nil || after.through != before.through || after.includes(reserved) {
			t.Fatalf("rolled-back marker %d visible at %+v: %v", reserved, after, err)
		}
	})
}

func TestDependencyReadAfterReadyRefusesAnApplicationWithoutAWriter(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		caller := dependencyCaller(t, fixture, "alice")
		stream, err := CallerEvents[deleteEvalPrincipal, deleteEvalActor, deleteEvalComment, p7EventOracleValue](
			context.Background(), caller, fixture.comments, golem.EventReadAfterReady[deleteEvalComment](),
		)
		if stream != nil {
			_ = stream.Close()
			t.Fatal("read-after-ready returned a stream without a writer")
		}
		if code, _ := events.CodeOf(err); code != events.CodeSubscriptionInvalid {
			t.Fatalf("unexpected admission error: %v", err)
		}
	})
}
