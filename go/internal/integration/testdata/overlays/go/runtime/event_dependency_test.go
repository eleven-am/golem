package runtime

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readplan "github.com/eleven-am/golem/go/internal/read/plan"
	"github.com/eleven-am/golem/go/internal/subscription"
)

func dependencyCommentPolicies() deleteEvalPolicies {
	return deleteEvalPolicies{
		comment: func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalComment], bool) {
			return fields.commentPost.Is(fields.postTitle.Eq("published")), true
		},
	}
}

func dependencyPostPolicies() deleteEvalPolicies {
	return deleteEvalPolicies{
		post: func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalPost], bool) {
			return fields.postComments.Some(fields.commentBody.Eq("hello")), true
		},
	}
}

func expectStreamEndsWithReason(t *testing.T, stream golem.EventStream[p7EventOracleValue], code events.ErrorCode, reason events.Reason) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := stream.Recv(ctx)
	if err == nil {
		t.Fatalf("stream delivered %x instead of ending with %s", value.validated.Metadata().EventID(), code)
	}
	gotCode, _ := events.CodeOf(err)
	gotReason, _ := events.ReasonOf(err)
	if gotCode != code || gotReason != reason {
		t.Fatalf("stream ended with %v (code %q reason %q), want %s %q", err, gotCode, gotReason, code, reason)
	}
}

func dependencyCaller(t *testing.T, fixture deleteEvalFixture, actor string) *Caller[deleteEvalPrincipal, deleteEvalActor] {
	t.Helper()
	caller, err := fixture.app.ForPrincipal(context.Background(), deleteEvalPrincipal{Name: actor})
	if err != nil {
		t.Fatal(err)
	}
	return caller
}

func TestDependencyDerivationNamesModelsFieldsAndMembership(t *testing.T) {
	cases := map[string]struct {
		policies deleteEvalPolicies
		model    func(deleteEvalFixture) golem.ModelID
		want     func(deleteEvalFixture) map[golem.ModelID]struct {
			fields     []golem.FieldID
			membership bool
		}
	}{
		"to-one hop": {
			policies: dependencyCommentPolicies(),
			model:    func(f deleteEvalFixture) golem.ModelID { return f.schema.Comment },
			want: func(f deleteEvalFixture) map[golem.ModelID]struct {
				fields     []golem.FieldID
				membership bool
			} {
				return map[golem.ModelID]struct {
					fields     []golem.FieldID
					membership bool
				}{f.schema.Post: {fields: []golem.FieldID{f.schema.PostID, f.schema.PostTitle}, membership: false}}
			},
		},
		"to-one chain": {
			policies: deleteEvalPolicies{comment: func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalComment], bool) {
				return fields.commentPost.Is(fields.postAuthor.Is(fields.userName.Eq("alice"))), true
			}},
			model: func(f deleteEvalFixture) golem.ModelID { return f.schema.Comment },
			want: func(f deleteEvalFixture) map[golem.ModelID]struct {
				fields     []golem.FieldID
				membership bool
			} {
				return map[golem.ModelID]struct {
					fields     []golem.FieldID
					membership bool
				}{
					f.schema.Post: {fields: []golem.FieldID{f.schema.PostID, f.schema.AuthorID}, membership: false},
					f.schema.User: {fields: []golem.FieldID{f.schema.UserID, f.schema.UserName}, membership: false},
				}
			},
		},
		"to-many hop": {
			policies: dependencyPostPolicies(),
			model:    func(f deleteEvalFixture) golem.ModelID { return f.schema.Post },
			want: func(f deleteEvalFixture) map[golem.ModelID]struct {
				fields     []golem.FieldID
				membership bool
			} {
				return map[golem.ModelID]struct {
					fields     []golem.FieldID
					membership bool
				}{f.schema.Comment: {fields: []golem.FieldID{f.schema.CommentBody, f.schema.CommentPostID}, membership: true}}
			},
		},
		"no hop": {
			policies: deleteEvalPolicies{},
			model:    func(f deleteEvalFixture) golem.ModelID { return f.schema.Comment },
			want: func(deleteEvalFixture) map[golem.ModelID]struct {
				fields     []golem.FieldID
				membership bool
			} {
				return nil
			},
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			runDeleteEvalProfiles(t, test.policies, func(t *testing.T, fixture deleteEvalFixture) {
				caller := dependencyCaller(t, fixture, "alice")
				model := test.model(fixture)
				row, filter, err := readplan.CallerReach(caller.policies, policyir.ModelID(model), nil, fixture.app.readLimits.plan.MaxRelationDepth)
				if err != nil {
					t.Fatal(err)
				}
				conditions := []policyir.Condition{row}
				if filter != nil {
					conditions = append(conditions, *filter)
				}
				found, err := fixture.app.eventDependencies(model, conditions, conditions)
				if err != nil {
					t.Fatal(err)
				}
				want := test.want(fixture)
				if len(found) != len(want) {
					t.Fatalf("dependencies = %+v, want %d models", found, len(want))
				}
				for _, item := range found {
					expected, present := want[item.model]
					if !present {
						t.Fatalf("unexpected dependency on %x", item.model)
					}
					if item.membership != expected.membership {
						t.Fatalf("model %x membership = %t, want %t", item.model, item.membership, expected.membership)
					}
					have := make(map[golem.FieldID]bool)
					for _, field := range item.fields {
						have[field] = true
					}
					for _, field := range expected.fields {
						if !have[field] {
							t.Fatalf("model %x does not watch field %x: %v", item.model, field, item.fields)
						}
					}
					if len(item.fields) != len(expected.fields) {
						t.Fatalf("model %x watches %d fields, want %d: %v", item.model, len(item.fields), len(expected.fields), item.fields)
					}
				}
			})
		})
	}
}

func TestDependencyDerivationIncludesTheFilterAReadHookAdds(t *testing.T) {
	policies := deleteEvalPolicies{
		hook: func(fields deleteEvalFields) golem.Predicate[deleteEvalComment] {
			return fields.commentPost.Is(fields.postTitle.Eq("published"))
		},
	}
	runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
		caller := dependencyCaller(t, fixture, "alice")
		state := &callerEventSubscription[deleteEvalPrincipal]{model: fixture.schema.Comment, readRequest: mustFrozenCommentRead(t, fixture)}
		conditions, err := fixture.app.eventDependencyConditions(context.Background(), caller, state)
		if err != nil {
			t.Fatal(err)
		}
		found, err := fixture.app.eventDependencies(fixture.schema.Comment, conditions, conditions)
		if err != nil {
			t.Fatal(err)
		}
		if len(found) != 1 || found[0].model != fixture.schema.Post {
			t.Fatalf("dependencies = %+v, want only the post the hook's filter reaches", found)
		}
	})
}

func TestDependencyRelationEndpointRefusesFieldsThatAreNotRelations(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		for name, field := range map[string]golem.FieldID{"absent field": {0xee}, "scalar field": fixture.schema.PostTitle} {
			_, err := fixture.app.eventRelationEndpoint(fixture.schema.Post, field)
			if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionInvalid {
				t.Fatalf("%s: error = %v, want %s", name, err, events.CodeSubscriptionInvalid)
			}
		}
		if _, err := fixture.app.eventRelationEndpoint(fixture.schema.Post, fixture.schema.PostComments); err != nil {
			t.Fatalf("a relation field was refused: %v", err)
		}
		if _, err := fixture.app.eventRelationEndpoint(fixture.schema.Comment, fixture.schema.PostComments); err == nil {
			t.Fatal("a relation field of another model was accepted")
		}
	})
}

func TestDependencyTransportLossEndsTheDependentStream(t *testing.T) {
	for name, test := range map[string]struct {
		failure error
		code    events.ErrorCode
		reason  events.Reason
	}{
		"transient": {events.Failure(events.CodeEventTransport), events.CodeSubscriptionResync, events.ReasonCoverageLost},
		"terminal":  {errors.New("transport closed"), events.CodeSubscriptionSourceClosed, ""},
	} {
		t.Run(name, func(t *testing.T) {
			runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
				fixture.transport.fail(fixture.schema.Post, test.failure)
				stream := fixture.subscribeComments(t, "alice")
				expectStreamEndsWithReason(t, stream, test.code, test.reason)
			})
		})
	}
}

func TestDependencySnapshotReadFailureEndsTheDependentStreamWithRevalidation(t *testing.T) {
	runTracedEventProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture, trace *p5SQLTrace) {
		stream := fixture.subscribeComments(t, "alice")
		var consumed atomic.Bool
		trace.setFault(func(statement string) error {
			if strings.Contains(statement, `"posts"`) && consumed.CompareAndSwap(false, true) {
				return errors.New("injected read fault")
			}
			return nil
		})
		defer trace.setFault(nil)
		fixture.publishPostEvent(t, golem.EventUpdated, 1, deleteEvalUUID(deleteEvalPublished), deleteEvalUUID(deleteEvalAlice), "published")
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionRevalidation, "")
	})
}

func TestDependencyResyncRetainsSnapshotOnlyWhenReadAuthorityIsPreserved(t *testing.T) {
	targetRevocation := deleteEvalPolicies{comment: func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalComment], bool) {
		return fields.commentBody.Eq("hello"), true
	}}
	for _, test := range []struct {
		name     string
		policies deleteEvalPolicies
		retain   bool
	}{
		{name: "caller filter", retain: true},
		{name: "root policy", policies: dependencyPostPolicies()},
		{name: "related row loses read access", policies: targetRevocation},
	} {
		t.Run(test.name, func(t *testing.T) {
			runDeleteEvalProfiles(t, test.policies, func(t *testing.T, fixture deleteEvalFixture) {
				where := golem.EventWhere(fixture.fields.postComments.Some(fixture.fields.commentBody.Eq("hello")))
				stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
				write := startDependencyPublisher(t, fixture)
				target := golem.GeneratedUniqueSelectorValue[deleteEvalComment](fixture.schema.Comment, fixture.schema.CommentKey,
					golem.GeneratedSelectorComponent(fixture.schema.CommentID, deleteEvalUUID(deleteEvalOnPub)))
				change := golem.GeneratedUpdateInput[deleteEvalComment](fixture.schema.Comment,
					golem.GeneratedSetFieldValue(fixture.schema.Comment, fixture.fields.commentBody, "changed"))
				if _, err := SystemUpdate(write, fixture.app.System(), fixture.comments, target, change); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, err := stream.Recv(ctx)
				code, _ := events.CodeOf(err)
				reason, _ := events.ReasonOf(err)
				if code != events.CodeSubscriptionResync || reason != events.ReasonDependencyChanged || events.RetainsSnapshot(err) != test.retain {
					t.Fatalf("dependency resync = %v, retain = %t, want retain = %t", err, events.RetainsSnapshot(err), test.retain)
				}
			})
		})
	}
}

func TestDependencyThroughToManyEndsOnCreateAndDeleteAndWhenTheVerdictIsUnknown(t *testing.T) {
	hello := func(fixture deleteEvalFixture) []mutationdecode.Cell {
		body, err := policyir.StringValue("hello")
		if err != nil {
			t.Fatal(err)
		}
		return []mutationdecode.Cell{
			mutationdecode.Value(policyir.FieldID(fixture.schema.CommentID), policyir.UUIDValue(deleteEvalUUID(deleteEvalOnPub))),
			mutationdecode.Value(policyir.FieldID(fixture.schema.CommentPostID), policyir.UUIDValue(deleteEvalUUID(deleteEvalPublished))),
			mutationdecode.Value(policyir.FieldID(fixture.schema.CommentBody), body),
		}
	}
	unreadable := func() deleteEvalPolicies {
		policies := dependencyPostPolicies()
		policies.comment = func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalComment], bool) {
			return fields.commentPID.Eq(deleteEvalUUID(deleteEvalDraft)), true
		}
		return policies
	}
	for name, test := range map[string]struct {
		policies func() deleteEvalPolicies
		limit    int
		publish  func(deleteEvalFixture)
		ends     bool
	}{
		"created": {policies: dependencyPostPolicies, ends: true, publish: func(f deleteEvalFixture) {
			f.publishCommentEvent(t, golem.EventCreated, 1, deleteEvalUUID(deleteEvalOnPub), deleteEvalUUID(deleteEvalPublished), "hello")
		}},
		"deleted": {policies: dependencyPostPolicies, ends: true, publish: func(f deleteEvalFixture) {
			f.publishDelete(t, f.schema.Comment, f.schema.CommentID, 2, hello(f))
		}},
		"deleted row the subscriber cannot read": {policies: unreadable, publish: func(f deleteEvalFixture) {
			f.publishDelete(t, f.schema.Comment, f.schema.CommentID, 3, hello(f))
		}},
		"created row the subscriber cannot read": {policies: unreadable, publish: func(f deleteEvalFixture) {
			f.publishCommentEvent(t, golem.EventCreated, 4, deleteEvalUUID(deleteEvalOnPub), deleteEvalUUID(deleteEvalPublished), "hello")
		}},
		"deleted with a dependency the judge cannot plan": {policies: unreadable, limit: 2, ends: true, publish: func(f deleteEvalFixture) {
			f.publishDelete(t, f.schema.Comment, f.schema.CommentID, 5, hello(f))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			runDeleteEvalProfiles(t, test.policies(), func(t *testing.T, fixture deleteEvalFixture) {
				if test.limit != 0 {
					fixture.app.readLimits.plan.MaxSelected = test.limit
				}
				stream := fixture.subscribeActor(t, fixture.schema.Post, "u0")
				test.publish(fixture)
				if test.ends {
					expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
					return
				}
				expectDeleteSilent(t, stream)
			})
		})
	}
}

func TestDependencyThroughToOneIgnoresCreatesAndDeletes(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		stream := fixture.subscribeComments(t, "alice")
		title, err := policyir.StringValue("published")
		if err != nil {
			t.Fatal(err)
		}
		cells := []mutationdecode.Cell{
			mutationdecode.Value(policyir.FieldID(fixture.schema.PostID), policyir.UUIDValue(deleteEvalUUID(deleteEvalPublished))),
			mutationdecode.Value(policyir.FieldID(fixture.schema.AuthorID), policyir.UUIDValue(deleteEvalUUID(deleteEvalAlice))),
			mutationdecode.Value(policyir.FieldID(fixture.schema.PostTitle), title),
		}
		fixture.publishRowEvent(t, golem.EventCreated, 1, fixture.schema.Post, cells, fixture.schema.PostID)
		fixture.publishDelete(t, fixture.schema.Post, fixture.schema.PostID, 2, cells)
		expectDeleteSilent(t, stream)
	})
}

func TestDependencyUpdateOutsideTheWatchedFieldsIsIgnored(t *testing.T) {
	policies := deleteEvalPolicies{
		comment: func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalComment], bool) {
			return fields.commentPost.Is(fields.postAuthorID.Eq(deleteEvalUUID(deleteEvalAlice))), true
		},
	}
	runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
		stream := fixture.subscribeComments(t, "alice")
		fixture.publishPostEvent(t, golem.EventUpdated, 1, deleteEvalUUID(deleteEvalPublished), deleteEvalUUID(deleteEvalAlice), "published")
		expectDeleteSilent(t, stream)
	})
}

func TestDependencyStreamsRespectSeparatePinnedParents(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		ctx := context.Background()
		caller := dependencyCaller(t, fixture, "alice")
		open := func(post byte) golem.EventStream[p7EventOracleValue] {
			where := golem.EventWhere(fixture.fields.commentPID.Eq(deleteEvalUUID(post)))
			stream, err := CallerEvents[deleteEvalPrincipal, deleteEvalActor, deleteEvalComment, p7EventOracleValue](ctx, caller, fixture.comments, where)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			return stream
		}
		first, second := open(deleteEvalPublished), open(deleteEvalDraft)
		fixture.retitlePost(t, deleteEvalPublished, "private")
		fixture.publishPostEvent(t, golem.EventUpdated, 901, deleteEvalUUID(deleteEvalPublished), deleteEvalUUID(deleteEvalAlice), "published")
		fixture.awaitSettled(t, golem.EventUpdated, 2)
		expectStreamEndsWithReason(t, first, events.CodeSubscriptionResync, events.ReasonDependencyChanged)

		fixture.retitlePost(t, deleteEvalDraft, "published")
		fixture.publishCommentEvent(t, golem.EventCreated, 902, deleteEvalUUID(deleteEvalOnDraft), deleteEvalUUID(deleteEvalDraft), "hi")
		expectDependencyDelivery(t, second, 902)
	})
}

func expectDependencyDelivery(t *testing.T, stream golem.EventStream[p7EventOracleValue], id uint16) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := stream.Recv(ctx)
	if err != nil {
		t.Fatalf("stream could not deliver event %x: %v", p7OracleID(id), err)
	}
	if value.validated.Metadata().EventID() != p7OracleID(id) {
		t.Fatalf("received event %x, want %x", value.validated.Metadata().EventID(), p7OracleID(id))
	}
}

func TestDependencyPinnedCollectionUsesCommittedDeleteCorrelation(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyPostPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		where := golem.EventWhere(fixture.fields.postID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
		unrelated := fixture.commentFact(t, 903, 1, deleteEvalOnDraft, deleteEvalDraft)
		fixture.publishDelete(t, fixture.schema.Comment, fixture.schema.CommentID, 903, unrelated.cells)
		fixture.awaitSettled(t, golem.EventDeleted, 1)
		fixture.publishPostEvent(t, golem.EventUpdated, 904, deleteEvalUUID(deleteEvalPublished), deleteEvalUUID(deleteEvalAlice), "published")
		expectDependencyDelivery(t, stream, 904)

		related := fixture.commentFact(t, 905, 1, deleteEvalOnPub, deleteEvalPublished)
		fixture.publishDelete(t, fixture.schema.Comment, fixture.schema.CommentID, 905, related.cells)
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyPinnedCollectionIgnoresCommittedCreateUnderAnotherParent(t *testing.T) {
	policies := dependencyPostPolicies()
	policies.dependencyEvidence = true
	runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
		where := golem.EventWhere(fixture.fields.postID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
		ctx := startDependencyPublisher(t, fixture)
		if _, err := SystemCreate(ctx, fixture.app.System(), fixture.comments, golem.GeneratedCreateInput[deleteEvalComment](fixture.schema.Comment,
			golem.GeneratedCreateFieldValue(fixture.schema.Comment, fixture.fields.commentID, deleteEvalUUID(93)),
			golem.GeneratedCreateFieldValue(fixture.schema.Comment, fixture.fields.commentPID, deleteEvalUUID(deleteEvalDraft)),
			golem.GeneratedCreateFieldValue(fixture.schema.Comment, fixture.fields.commentBody, "hello"),
		)); err != nil {
			t.Fatal(err)
		}
		fixture.awaitSettled(t, golem.EventCreated, 1)
		fixture.publishPostEvent(t, golem.EventUpdated, 913, deleteEvalUUID(deleteEvalPublished), deleteEvalUUID(deleteEvalAlice), "published")
		expectDependencyDelivery(t, stream, 913)
	})
}

func startDependencyPublisher(t *testing.T, fixture deleteEvalFixture) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- fixture.app.RunEventPublisher(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-result:
			if err != nil {
				t.Errorf("publisher: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("publisher did not stop")
		}
	})
	return ctx
}

func TestDependencyPinnedCollectionUsesBothCommittedParentsForMoves(t *testing.T) {
	for _, test := range []struct {
		name        string
		comment, to byte
		resync      bool
	}{
		{"unrelated", deleteEvalOnDraft, 94, false},
		{"into scope", deleteEvalOnDraft, deleteEvalPublished, true},
		{"out of scope", deleteEvalOnPub, deleteEvalDraft, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			policies := dependencyPostPolicies()
			policies.dependencyEvidence = true
			runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
				table := nestedAcceptanceTable(fixture.app, fixture.schema.Post)
				fixture.exec(t, `INSERT INTO `+table+` ("id","author_id","title") VALUES (?,?,?)`,
					mutationResultUUIDText(94), mutationResultUUIDText(deleteEvalBob), "other")
				where := golem.EventWhere(fixture.fields.postID.Eq(deleteEvalUUID(deleteEvalPublished)))
				stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
				ctx := startDependencyPublisher(t, fixture)
				target := golem.GeneratedUniqueSelectorValue[deleteEvalComment](fixture.schema.Comment, fixture.schema.CommentKey,
					golem.GeneratedSelectorComponent(fixture.schema.CommentID, deleteEvalUUID(test.comment)))
				change := golem.GeneratedUpdateInput[deleteEvalComment](fixture.schema.Comment,
					golem.GeneratedSetFieldValue(fixture.schema.Comment, fixture.fields.commentPID, deleteEvalUUID(test.to)))
				if _, err := SystemUpdate(ctx, fixture.app.System(), fixture.comments, target, change); err != nil {
					t.Fatal(err)
				}
				if test.resync {
					expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
					return
				}
				fixture.awaitSettled(t, golem.EventUpdated, 1)
				fixture.publishPostEvent(t, golem.EventUpdated, 914, deleteEvalUUID(deleteEvalPublished), deleteEvalUUID(deleteEvalAlice), "published")
				expectDependencyDelivery(t, stream, 914)
			})
		})
	}
}

func updateDependencyPostTitle(ctx context.Context, fixture deleteEvalFixture, title string) error {
	target := golem.GeneratedUniqueSelectorValue[deleteEvalPost](fixture.schema.Post, fixture.schema.PostKey,
		golem.GeneratedSelectorComponent(fixture.schema.PostID, deleteEvalUUID(deleteEvalPublished)))
	change := golem.GeneratedUpdateInput[deleteEvalPost](fixture.schema.Post,
		golem.GeneratedSetFieldValue(fixture.schema.Post, fixture.fields.postTitle, title))
	_, err := SystemUpdate(ctx, fixture.app.System(), fixture.posts, target, change)
	return err
}

func TestDependencyReadAfterReadyIgnoresVisibleCommitAndResyncsForNextCommit(t *testing.T) {
	policies := deleteEvalPolicies{
		dependencyEvidence: true,
		comment: func(fields deleteEvalFields, _ deleteEvalActor) (golem.Predicate[deleteEvalComment], bool) {
			return fields.commentPost.Is(fields.postTitle.Eq("published").Or(fields.postTitle.Eq("replacement"))), true
		},
	}
	runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
		ctx := context.Background()
		if err := updateDependencyPostTitle(ctx, fixture, "replacement"); err != nil {
			t.Fatal(err)
		}
		where := golem.EventWhere(fixture.fields.commentPID.Eq(deleteEvalUUID(deleteEvalPublished)))
		ordinary := fixture.subscribeComments(t, "alice", where)
		baseline := fixture.subscribeComments(t, "alice", where, golem.EventReadAfterReady[deleteEvalComment]())
		if !fixture.liveCommentVisible(t, "alice", deleteEvalOnPub) {
			t.Fatal("fresh read did not see the replacement post")
		}
		startDependencyPublisher(t, fixture)
		fixture.awaitSettled(t, golem.EventUpdated, 2)
		expectStreamEndsWithReason(t, ordinary, events.CodeSubscriptionResync, events.ReasonDependencyChanged)

		fixture.publishCommentEvent(t, golem.EventCreated, 915, deleteEvalUUID(deleteEvalOnPub), deleteEvalUUID(deleteEvalPublished), "hello")
		expectDependencyDelivery(t, baseline, 915)

		if err := updateDependencyPostTitle(ctx, fixture, "private"); err != nil {
			t.Fatal(err)
		}
		expectStreamEndsWithReason(t, baseline, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyDelayedPublicationResyncsAfterSubscriptionStarts(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		if !fixture.liveCommentVisible(t, "alice", deleteEvalOnPub) {
			t.Fatal("baseline comment is not visible")
		}
		rows := fixture.factRows(t, 906, fixture.postUpdate(t, 907, 1, deleteEvalPublished, deleteEvalAlice, "published"))
		namespace, _ := fixture.app.registry.PhysicalSystemNamespace(fixture.app.eventProvider)
		inserts, err := mutationfact.RenderInsertsAt(fixture.app.provider, string(namespace), rows, 1000)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := fixture.app.database.BeginTxx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		table := nestedAcceptanceTable(fixture.app, fixture.schema.Post)
		change := `UPDATE ` + table + ` SET "title" = ?, "golem_version" = 7 WHERE "id" = ?`
		if _, err := tx.Exec(tx.Rebind(change), "private", mutationResultUUIDText(deleteEvalPublished)); err != nil {
			t.Fatal(err)
		}
		for _, insert := range inserts {
			if _, err := tx.Exec(insert.SQL(), insert.Args()...); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		where := golem.EventWhere(fixture.fields.commentPID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeComments(t, "alice", where)
		if fixture.liveCommentVisible(t, "alice", deleteEvalOnPub) {
			t.Fatal("the read after admission did not observe the committed change")
		}
		fixture.publishRows(t, 906, rows)
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyPinnedCollectionUsesBeforeImageOfMovedRow(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyPostPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		where := golem.EventWhere(fixture.fields.postID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
		table := nestedAcceptanceTable(fixture.app, fixture.schema.Comment)
		fixture.exec(t, `UPDATE `+table+` SET "post_id" = ?, "golem_version" = 7 WHERE "id" = ?`,
			mutationResultUUIDText(deleteEvalDraft), mutationResultUUIDText(deleteEvalOnPub))
		fixture.publishCommentEvent(t, golem.EventUpdated, 908, deleteEvalUUID(deleteEvalOnPub), deleteEvalUUID(deleteEvalPublished), "hello")
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyPinnedCollectionWithoutCommitImageRemainsConservative(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyPostPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		where := golem.EventWhere(fixture.fields.postID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
		fact := fixture.commentFact(t, 910, 1, deleteEvalOnDraft, deleteEvalDraft)
		fact.action = mutationir.FactUpdated
		rows := fixture.factRows(t, 909, fact)
		fixture.publishRows(t, 909, rows)
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyPinnedCollectionDoesNotUseUnstampedForeignKeyAsProof(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyPostPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		where := golem.EventWhere(fixture.fields.postID.Eq(deleteEvalUUID(deleteEvalPublished)))
		stream := fixture.subscribeActor(t, fixture.schema.Post, "alice", where)
		table := nestedAcceptanceTable(fixture.app, fixture.schema.Comment)
		fixture.exec(t, `UPDATE `+table+` SET "golem_version" = 7 WHERE "id" = ?`, mutationResultUUIDText(deleteEvalOnPub))
		fixture.exec(t, `UPDATE `+table+` SET "post_id" = ? WHERE "id" = ?`,
			mutationResultUUIDText(deleteEvalDraft), mutationResultUUIDText(deleteEvalOnPub))
		fixture.publishCommentEvent(t, golem.EventCreated, 912, deleteEvalUUID(deleteEvalOnPub), deleteEvalUUID(deleteEvalPublished), "hello")
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonDependencyChanged)
	})
}

func TestDependencyChecksCurrentHookBeforeExcludingAFormerlyUnrelatedRow(t *testing.T) {
	var moved atomic.Bool
	policies := dependencyCommentPolicies()
	policies.hook = func(fields deleteEvalFields) golem.Predicate[deleteEvalComment] {
		post := deleteEvalPublished
		if moved.Load() {
			post = deleteEvalDraft
		}
		return fields.commentPID.Eq(deleteEvalUUID(post))
	}
	runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
		moved.Store(false)
		stream := fixture.subscribeComments(t, "alice")
		moved.Store(true)
		fixture.retitlePost(t, deleteEvalDraft, "private")
		fixture.publishPostEvent(t, golem.EventUpdated, 911, deleteEvalUUID(deleteEvalDraft), deleteEvalUUID(deleteEvalBob), "published")
		expectStreamEndsWithReason(t, stream, events.CodeSubscriptionResync, events.ReasonAuthorizationChanged)
	})
}

func TestDependencyOpenRefusals(t *testing.T) {
	t.Run("a read hook that fails at open", func(t *testing.T) {
		var failing atomic.Bool
		policies := dependencyCommentPolicies()
		policies.hook = func(deleteEvalFields) golem.Predicate[deleteEvalComment] { return golem.All[deleteEvalComment]() }
		policies.hookFails = &failing
		runDeleteEvalProfiles(t, policies, func(t *testing.T, fixture deleteEvalFixture) {
			failing.Store(true)
			caller := dependencyCaller(t, fixture, "alice")
			stream, err := CallerEvents[deleteEvalPrincipal, deleteEvalActor, deleteEvalComment, p7EventOracleValue](context.Background(), caller, fixture.comments)
			if stream != nil {
				_ = stream.Close()
			}
			if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionRevalidation {
				t.Fatalf("open error = %v, want %s", err, events.CodeSubscriptionRevalidation)
			}
		})
	})
	t.Run("a reach that cannot be expanded", func(t *testing.T) {
		runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
			caller := dependencyCaller(t, fixture, "alice")
			state := &callerEventSubscription[deleteEvalPrincipal]{model: fixture.schema.Comment, readRequest: mustFrozenCommentRead(t, fixture)}
			fixture.app.readLimits.plan.MaxRelationDepth = -1
			_, err := fixture.app.eventDependencyConditions(context.Background(), caller, state)
			if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionRevalidation {
				t.Fatalf("conditions error = %v, want %s", err, events.CodeSubscriptionRevalidation)
			}
		})
	})
	t.Run("a dependency subscribed after the caller's context ended", func(t *testing.T) {
		runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
			ctx, cancel := context.WithCancel(context.Background())
			caller := dependencyCaller(t, fixture, "alice")
			cancel()
			stream, err := CallerEvents[deleteEvalPrincipal, deleteEvalActor, deleteEvalComment, p7EventOracleValue](ctx, caller, fixture.comments)
			if stream != nil {
				_ = stream.Close()
			}
			if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionCancelled {
				t.Fatalf("open error = %v, want %s", err, events.CodeSubscriptionCancelled)
			}
		})
	})
}

func mustFrozenCommentRead(t *testing.T, fixture deleteEvalFixture) golem.FrozenReadRequest {
	t.Helper()
	metadata, present := fixture.app.eventRegistry.Lookup(fixture.schema.Comment)
	if !present {
		t.Fatal("comment event metadata is absent")
	}
	request, _, err := eventReadRequest(fixture.app.registry, mustFrozenEventRequest(t, fixture), metadata)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func mustFrozenEventRequest(t *testing.T, fixture deleteEvalFixture) golem.FrozenEventRequest {
	t.Helper()
	request, err := golem.RuntimeFreezeEventOptions(fixture.comments)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestDependencyChangedRefusesAnUnknownAction(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		metadata, _ := fixture.app.eventRegistry.Lookup(fixture.schema.Post)
		member := &eventDependencyMember{metadata: metadata, membership: true}
		changed, err := fixture.app.dependencyChanged(member, &eventNoticeShared{})
		if code, ok := events.CodeOf(err); changed || !ok || code != events.CodeSubscriptionSourceClosed {
			t.Fatalf("changed=%t error=%v, want %s", changed, err, events.CodeSubscriptionSourceClosed)
		}
	})
}

func TestEvaluateDependencyRefusesNoticesItCannotTrust(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		metadata, _ := fixture.app.eventRegistry.Lookup(fixture.schema.Post)
		member := &eventDependencyMember{metadata: metadata}
		for name, shared := range map[string]any{
			"absent":       nil,
			"another type": "shared",
			"failed":       &eventNoticeShared{failed: true},
			"other schema": &eventNoticeShared{},
			"typed nil":    (*eventNoticeShared)(nil),
		} {
			_, err := fixture.app.evaluateDependency(context.Background(), member, shared)
			if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionSourceClosed {
				t.Fatalf("%s: error = %v, want %s", name, err, events.CodeSubscriptionSourceClosed)
			}
		}
	})
}

func TestDependencyBeforeImageAndVerdictAreUnknownWithoutAnIdentityOrAJudge(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		metadata, _ := fixture.app.eventRegistry.Lookup(fixture.schema.Post)
		row, err := policyir.NewConstant(policyir.ModelID(fixture.schema.Post), true)
		if err != nil {
			t.Fatal(err)
		}
		member := &eventDependencyMember{metadata: metadata, judge: &eventJudgeSpec{row: row}}
		evaluator, imaged := fixture.app.dependencyBeforeImage(member, mutationfact.Envelope{})
		if evaluator != nil || imaged {
			t.Fatalf("a fact with no identity produced an evaluator %v (imaged %t)", evaluator, imaged)
		}
		if verdict := dependencyVerdict(member, evaluator); verdict != deleteUnknown {
			t.Fatalf("verdict without an evaluator = %v, want unknown", verdict)
		}
		if verdict := dependencyVerdict(&eventDependencyMember{metadata: metadata}, &deleteEvaluator{}); verdict != deleteUnknown {
			t.Fatalf("verdict without a judge = %v, want unknown", verdict)
		}
		if verdict := dependencyVerdict(member, &deleteEvaluator{model: policyir.ModelID(fixture.schema.Post)}); verdict != deleteTrue {
			t.Fatalf("verdict of a constant-true rule = %v, want true", verdict)
		}
	})
}

func TestDependencyFieldsDifferComparesTheBeforeImageWithTheCurrentRow(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		registry := fixture.schema.Registry
		title := func(value string) policyir.Value {
			result, err := policyir.StringValue(value)
			if err != nil {
				t.Fatal(err)
			}
			return result
		}
		cells := func(value string) []mutationdecode.Cell {
			return withTestRowVersion(registry, fixture.schema.Post, []mutationdecode.Cell{
				mutationdecode.Value(policyir.FieldID(fixture.schema.PostID), policyir.UUIDValue(deleteEvalUUID(deleteEvalPublished))),
				mutationdecode.Value(policyir.FieldID(fixture.schema.AuthorID), policyir.UUIDValue(deleteEvalUUID(deleteEvalAlice))),
				mutationdecode.Value(policyir.FieldID(fixture.schema.PostTitle), title(value)),
			})
		}
		before := make(map[policyir.FieldID]mutationdecode.Cell)
		for _, cell := range cells("published") {
			before[cell.FieldID()] = cell
		}
		snapshot := func(value string, drop ...golem.FieldID) *eventSnapshot {
			byField := make(map[policyir.FieldID]mutationdecode.Cell)
			for _, cell := range cells(value) {
				byField[cell.FieldID()] = cell
			}
			for _, field := range drop {
				delete(byField, policyir.FieldID(field))
			}
			return &eventSnapshot{found: true, evaluator: &deleteEvaluator{cells: byField}}
		}
		watch := []golem.FieldID{fixture.schema.PostTitle}
		for name, test := range map[string]struct {
			watch    []golem.FieldID
			snapshot *eventSnapshot
			want     bool
		}{
			"no snapshot":                {watch, nil, true},
			"row no longer present":      {watch, &eventSnapshot{}, true},
			"watched field unchanged":    {watch, snapshot("published"), false},
			"unwatched field changed":    {[]golem.FieldID{fixture.schema.AuthorID}, snapshot("edited"), false},
			"watched field changed":      {watch, snapshot("edited"), true},
			"before image lacks field":   {[]golem.FieldID{{0xee}}, snapshot("published"), true},
			"current row lacks field":    {watch, snapshot("published", fixture.schema.PostTitle), true},
			"no watched fields at all":   {nil, snapshot("edited"), false},
			"identity and title changed": {[]golem.FieldID{fixture.schema.PostID, fixture.schema.PostTitle}, snapshot("edited"), true},
		} {
			if got := dependencyFieldsDiffer(test.watch, before, test.snapshot); got != test.want {
				t.Fatalf("%s: differ = %t, want %t", name, got, test.want)
			}
		}
	})
}

func TestDependentsHoldTheFirstFailureUntilTheParentAttaches(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		first := events.FailureWithReason(events.CodeSubscriptionResync, events.ReasonDependencyChanged, "")
		dependents := &eventDependents{}
		dependents.end(first)
		dependents.end(events.Failure(events.CodeSubscriptionRevalidation))
		parent := fixture.dependencyStream(t, "parent")
		dependents.attach(parent)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := parent.Recv(ctx); !errors.Is(err, first) {
			t.Fatalf("parent ended with %v, want the first failure", err)
		}
		late := fixture.dependencyStream(t, "late")
		attached := &eventDependents{}
		attached.attach(late)
		attached.end(first)
		if _, err := late.Recv(ctx); !errors.Is(err, first) {
			t.Fatalf("an attached parent ended with %v, want the failure", err)
		}
	})
}

func TestDependentsCloseEveryDependencyStreamOnce(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		dependents := &eventDependents{}
		one, two := fixture.dependencyStream(t, "one"), fixture.dependencyStream(t, "two")
		dependents.streams = []*subscription.Stream[any]{one, two}
		dependents.closeAll()
		dependents.closeAll()
		for name, stream := range map[string]*subscription.Stream[any]{"one": one, "two": two} {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_, err := stream.Recv(ctx)
			cancel()
			if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionCancelled || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%s ended with %v, want %s from the close", name, err, events.CodeSubscriptionCancelled)
			}
		}
	})
}

func TestDroppedDependencyEndsItsParentWithTheDependencysFailure(t *testing.T) {
	runDeleteEvalProfiles(t, deleteEvalPolicies{}, func(t *testing.T, fixture deleteEvalFixture) {
		parent := fixture.dependencyStream(t, "parent")
		owner := &eventDependents{}
		owner.attach(parent)
		failure := events.Failure(events.CodeSubscriptionRevalidation)
		(&eventDependencyMember{owner: owner}).dropped(nil, failure)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := parent.Recv(ctx); !errors.Is(err, failure) {
			t.Fatalf("parent ended with %v, want the dependency's failure", err)
		}
	})
}

func (fixture deleteEvalFixture) dependencyStream(t *testing.T, name string) *subscription.Stream[any] {
	t.Helper()
	metadata, present := fixture.app.eventRegistry.Lookup(fixture.schema.Post)
	if !present {
		t.Fatal("post event metadata is absent")
	}
	hub, err := fixture.app.eventHub(fixture.schema.Post)
	if err != nil {
		t.Fatal(err)
	}
	key, err := fixture.app.eventSubscriberKey(fixture.schema.Post, metadata, nil, readplan.Plan{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := hub.SubscribeWithState(ctx, key, &eventDependencyMember{metadata: metadata}, nil)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return stream
}

func TestInvalidatePoliciesEndsEveryEventStreamWithResyncAndWorksWithoutACache(t *testing.T) {
	runDeleteEvalProfiles(t, dependencyCommentPolicies(), func(t *testing.T, fixture deleteEvalFixture) {
		dependent := fixture.subscribeComments(t, "alice")
		posts := fixture.subscribeActor(t, fixture.schema.Post, "alice")
		fixture.app.InvalidatePolicies()
		expectStreamEndsWithReason(t, dependent, events.CodeSubscriptionResync, events.ReasonPolicyChanged)
		expectStreamEndsWithReason(t, posts, events.CodeSubscriptionResync, events.ReasonPolicyChanged)
		fixture.app.policyCache = nil
		uncached := fixture.subscribeComments(t, "alice")
		fixture.app.InvalidatePolicies()
		expectStreamEndsWithReason(t, uncached, events.CodeSubscriptionResync, events.ReasonPolicyChanged)
		var absent *App[deleteEvalPrincipal, deleteEvalActor]
		absent.InvalidatePolicies()
	})
}
