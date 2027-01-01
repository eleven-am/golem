package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/identity/isis"
	"github.com/eleven-am/golem/go/identity/isis/capability"
	"github.com/eleven-am/golem/go/provider/sqlite"
	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"

	"github.com/eleven-am/golem/go/examples/social/social"
)

const (
	isisAppOrigin   = "https://social.example.test"
	isisResourceURI = "https://api.social.example.test/graphql"
	isisProxy       = "192.0.2.10:4000"
	moderators      = "moderators"
	moderateScope   = "social.moderate"
	memberScope     = "social.member"
)

const member capability.Set = 1 << 1

type isisPrincipal struct {
	auditID      string
	userID       golem.UUID
	capabilities capability.Set
}

type isisWorld struct {
	fake        *isistest.Server
	application *social.App[isisPrincipal]
	draftID     string
	users       map[string]golem.UUID
}

func TestIsisBindingCarriesCapabilitiesIntoSocialPolicies(t *testing.T) {
	world := openIsisWorld(t)
	admission := isis.Admission{
		Session:      social.Moderate | member,
		Scopes:       []isis.ScopeGrant{{Scope: memberScope, Capabilities: member}, {Scope: moderateScope, Capabilities: social.Moderate}},
		Requirements: []isis.Requirement{{Capabilities: social.Moderate, Group: moderators}},
	}

	t.Run("a moderator session reads drafts through the post policy", func(t *testing.T) {
		handler := world.handler(t, isis.ModeGate, isisAppOrigin, admission)
		status, _, posts := world.listPosts(t, handler, world.sessionRequest("moderator", []string{memberScope, moderateScope}, moderators))
		if status != http.StatusOK || !slices.Contains(posts, world.draftID) {
			t.Fatalf("status %d, posts %v, want the draft %s", status, posts, world.draftID)
		}
	})
	t.Run("a session without Moderate is admitted but does not read drafts", func(t *testing.T) {
		handler := world.handler(t, isis.ModeGate, isisAppOrigin, admission)
		status, _, posts := world.listPosts(t, handler, world.sessionRequest("reader", []string{memberScope}))
		if status != http.StatusOK || slices.Contains(posts, world.draftID) {
			t.Fatalf("status %d, posts %v, want no draft", status, posts)
		}
	})
	t.Run("a moderator session not entitled to moderate does not read drafts", func(t *testing.T) {
		handler := world.handler(t, isis.ModeGate, isisAppOrigin, admission)
		status, _, posts := world.listPosts(t, handler, world.sessionRequest("moderator", []string{memberScope}, moderators))
		if status != http.StatusOK || slices.Contains(posts, world.draftID) {
			t.Fatalf("status %d, posts %v, want no draft without the moderate entitlement", status, posts)
		}
	})
	t.Run("a session from a peer other than the trusted proxy is refused", func(t *testing.T) {
		handler := world.handler(t, isis.ModeGate, isisAppOrigin, admission)
		request := world.sessionRequest("moderator", []string{memberScope, moderateScope}, moderators)
		request.RemoteAddr = "192.0.2.11:4000"
		status, _, _ := world.listPosts(t, handler, request)
		if status != http.StatusUnauthorized {
			t.Fatalf("status %d, want 401 for an assertion from an untrusted peer", status)
		}
	})
	t.Run("a moderate-scoped token reads drafts through the post policy", func(t *testing.T) {
		handler := world.handler(t, isis.ModeResource, isisResourceURI, admission)
		status, _, posts := world.listPosts(t, handler, world.tokenRequest("moderator", moderateScope))
		if status != http.StatusOK || !slices.Contains(posts, world.draftID) {
			t.Fatalf("status %d, posts %v, want the draft %s", status, posts, world.draftID)
		}
	})
	t.Run("a token with an unmapped scope is told to request the least-privileged scope", func(t *testing.T) {
		handler := world.handler(t, isis.ModeResource, isisResourceURI, admission)
		status, challenges, _ := world.listPosts(t, handler, world.tokenRequest("moderator", "social.other"))
		want := []string{`Bearer error="insufficient_scope", scope="social.member", resource_metadata="https://api.social.example.test/.well-known/oauth-protected-resource/graphql"`}
		if status != http.StatusForbidden || !slices.Equal(challenges, want) {
			t.Fatalf("status %d, challenges %q, want 403 with %q", status, challenges, want)
		}
	})
	t.Run("a request without a credential is challenged", func(t *testing.T) {
		handler := world.handler(t, isis.ModeResource, isisResourceURI, admission)
		status, challenges, _ := world.listPosts(t, handler, postsQuery(isisResourceURI))
		metadata := `resource_metadata="https://api.social.example.test/.well-known/oauth-protected-resource/graphql"`
		want := []string{"Bearer " + metadata, `DPoP algs="ES256 RS256 EdDSA", ` + metadata}
		if status != http.StatusUnauthorized || !slices.Equal(challenges, want) {
			t.Fatalf("status %d, challenges %q, want 401 with %q", status, challenges, want)
		}
	})
}

func openIsisWorld(t *testing.T) isisWorld {
	t.Helper()
	ctx := context.Background()
	dsn := "file:" + t.TempDir() + "/isis.sqlite"
	applyReviewedSQLiteMigration(t, socialHostRoot(t), dsn)
	database, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	transport, err := events.NewMemoryTransport(events.MemoryLimits{Buffer: 16})
	if err != nil {
		t.Fatal(err)
	}
	application, err := social.Open(ctx, social.Config[isisPrincipal]{
		Database:       database,
		EventTransport: transport,
		ResolvePrincipal: func(_ context.Context, principal isisPrincipal) (social.Actor, error) {
			return social.Actor{UserID: principal.userID, Authenticated: true, Capabilities: principal.capabilities}, nil
		},
		SnapshotPrincipal:   func(principal isisPrincipal) (isisPrincipal, error) { return principal, nil },
		SnapshotActor:       func(actor social.Actor) (social.Actor, error) { return actor, nil },
		AuditPrincipal:      func(principal isisPrincipal) string { return principal.auditID },
		ReportScopedQuery:   func(context.Context, golem.ScopedAuditRecord) {},
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		AfterCommitError: func(_ context.Context, failure golem.AfterCommitFailure) {
			t.Errorf("after-commit hook failed: %v", failure.Operation())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	world := isisWorld{
		fake:        isistest.NewServer(t),
		application: application,
		users: map[string]golem.UUID{
			"author":    mustUUID(t, "14000000-0000-0000-0000-000000000001"),
			"moderator": mustUUID(t, "14000000-0000-0000-0000-000000000002"),
			"reader":    mustUUID(t, "14000000-0000-0000-0000-000000000003"),
		},
	}
	world.draftID = world.createDraft(t)
	return world
}

func (world isisWorld) createDraft(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	system := world.application.System()
	author := world.users["author"]
	if _, err := system.Users.Create(ctx, social.Users.Create(social.Users.ID.Create(author), social.Users.Handle.Create("author"), social.Users.Email.Create("author@example.test"))); err != nil {
		t.Fatal(err)
	}
	draft := mustUUID(t, "24000000-0000-0000-0000-000000000001")
	if _, err := system.Posts.Create(ctx, social.Posts.Create(
		social.Posts.ID.Create(draft), social.Posts.AuthorID.Create(author),
		social.Posts.Title.Create("draft"), social.Posts.Body.Create("unpublished"), social.Posts.Published.Create(false),
		social.Posts.LiveDate.Create(mustDate(t, "2026-08-09")), social.Posts.LiveTime.Create(mustTime(t, "13:14:15")),
		social.Posts.Metadata.Create(mustJSON(t, `{"language":"en","pinned":false}`)),
		social.Posts.Topics.Create(golem.List[string]{"draft"}),
	)); err != nil {
		t.Fatal(err)
	}
	return draft.String()
}

func (world isisWorld) handler(t *testing.T, mode isis.Mode, audience string, admission isis.Admission) http.Handler {
	t.Helper()
	authenticator, err := isis.Open(context.Background(), isis.Config{
		Issuer:              world.fake.URL(),
		Mode:                mode,
		Audience:            audience,
		TrustedProxies:      []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")},
		HTTPClient:          world.fake.HTTPClient(),
		AllowInsecureIssuer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := isis.Bind(authenticator, admission, world.resolve, isis.BindOptions{
		ReportError: func(_ *http.Request, err error) { t.Errorf("binding reported %v", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := world.application.GraphQL(social.GraphQLConfig[isisPrincipal]{
		PrincipalFromContext: binding.PrincipalFromContext,
		ReportInternalError:  func(_ context.Context, err error) { t.Errorf("internal GraphQL error: %v", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = graph.Shutdown(context.Background()) })
	return binding.Middleware(graph.Handler())
}

func (world isisWorld) resolve(_ context.Context, decision isis.Decision) (isisPrincipal, error) {
	userID, known := world.users[decision.Identity.Caller.Subject]
	if !known {
		return isisPrincipal{}, isis.ErrDenied
	}
	return isisPrincipal{auditID: decision.Identity.AuditID(), userID: userID, capabilities: decision.Capabilities}, nil
}

func (world isisWorld) sessionRequest(subject string, entitlement []string, groups ...string) *http.Request {
	caller := sdk.Caller{Subject: subject, Kind: sdk.SubjectUser, Credential: sdk.CredentialSession, ClientID: "web", Scopes: entitlement, Groups: groups, GroupsStated: true}
	request := postsQuery(isisAppOrigin + "/graphql")
	request.RemoteAddr = isisProxy
	request.Header.Set("X-Isis-Assertion", world.fake.AssertionBoundTo(isisAppOrigin, caller, request.Method, isisAppOrigin+"/graphql"))
	return request
}

func (world isisWorld) tokenRequest(subject string, scopes ...string) *http.Request {
	caller := sdk.Caller{Subject: subject, Kind: sdk.SubjectUser, Credential: sdk.CredentialOAuth, ClientID: "cli", Scopes: scopes, Groups: []string{moderators}}
	request := postsQuery(isisResourceURI)
	request.Header.Set("Authorization", "Bearer "+world.fake.AccessToken(isistest.AccessToken{Resource: isisResourceURI, Caller: caller}))
	return request
}

func (world isisWorld) listPosts(t *testing.T, handler http.Handler, request *http.Request) (int, []string, []string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	challenges := recorder.Header().Values("WWW-Authenticate")
	if recorder.Code != http.StatusOK {
		return recorder.Code, challenges, nil
	}
	var response struct {
		Data struct {
			Posts struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			} `json:"posts"`
		} `json:"data"`
		Errors []map[string]any `json:"errors"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil || len(response.Errors) != 0 {
		t.Fatalf("GraphQL response %s: %v", recorder.Body.String(), err)
	}
	posts := make([]string, 0, len(response.Data.Posts.Items))
	for _, post := range response.Data.Posts.Items {
		posts = append(posts, post.ID)
	}
	return recorder.Code, challenges, posts
}

func postsQuery(target string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"query":"query { posts { items { id } } }"}`))
	request.Header.Set("Content-Type", "application/json")
	return request
}
