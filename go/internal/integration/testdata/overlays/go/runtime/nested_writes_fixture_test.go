package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/physical"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/runtime/testdata/nestedwrites"
)

func nestedWritesGenerationRequest(directory string) pipeline.Request {
	return pipeline.Request{
		Compile:    compile.Config{Dir: directory, Pattern: ".", Root: "DefineSchema"},
		AppPackage: modelcodegen.PackageSpec{ImportPath: "github.com/eleven-am/golem/go/runtime/testdata/nestedwrites", PackageName: "nestedwrites", Directory: directory},
		Lowerers:   []physical.Lowerer{testproviders.SQLite()},
	}
}

func TestNestedWritesGeneratedFixtureRegeneratesByteIdentically(t *testing.T) {
	moduleRoot := p5ExtensionModuleRoot(t)
	directory := filepath.Join(moduleRoot, "runtime", "testdata", "nestedwrites")
	result, err := pipeline.Build(context.Background(), nestedWritesGenerationRequest(directory))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for path, content := range p5ExtensionArtifactMap(result) {
		if !strings.HasPrefix(path, "runtime/testdata/nestedwrites/") {
			continue
		}
		checked++
		committed, err := os.ReadFile(filepath.Join(moduleRoot, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content, committed) {
			t.Fatalf("committed generated fixture is stale: %s: %s", path, p5ExtensionFirstDifference(committed, content))
		}
	}
	if checked == 0 {
		t.Fatal("no generated artifact belongs to the fixture")
	}
}

type nestedWritesPrincipalKey struct{}

type nestedWritesHarness struct {
	app    *nestedwrites.App[nestedwrites.Principal]
	server *nestedwrites.GraphQLServer
}

func newNestedWritesHarness(t *testing.T) *nestedWritesHarness {
	t.Helper()
	ctx := context.Background()
	provider := testproviders.SQLite()
	database, err := provider.Open(ctx, "file:"+filepath.Join(t.TempDir(), "nested-writes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	var encoded []byte
	for _, document := range nestedwrites.GolemGeneratedSchemaBundle().Providers() {
		if document.Provider() == golem.SQLite {
			encoded = document.Schema().Bytes()
		}
	}
	schema, err := physical.CanonicalDecode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.ApplyInitial(ctx, database, schema); err != nil {
		t.Fatal(err)
	}
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := nestedwrites.Open(ctx, nestedwrites.Config[nestedwrites.Principal]{
		Database:            p8AdoptTracedProviderHandle(database, p5ExtensionProviderProfiles()[0]),
		EventTransport:      transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(_ context.Context, principal nestedwrites.Principal) (nestedwrites.Actor, error) {
			return nestedwrites.Actor{UserID: principal.UserID}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := app.GraphQL(nestedwrites.GraphQLConfig[nestedwrites.Principal]{
		PrincipalFromContext: func(ctx context.Context) (nestedwrites.Principal, bool) {
			principal, ok := ctx.Value(nestedWritesPrincipalKey{}).(nestedwrites.Principal)
			return principal, ok
		},
		ReportInternalError: func(_ context.Context, err error) { t.Errorf("reported GraphQL error: %v", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return &nestedWritesHarness{app: app, server: server}
}

func (harness *nestedWritesHarness) graphql(t *testing.T, user golem.UUID, query string) p5ExtensionGraphQLResponse {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(payload))
	request = request.WithContext(context.WithValue(request.Context(), nestedWritesPrincipalKey{}, nestedwrites.Principal{UserID: user}))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	harness.server.Handler().ServeHTTP(recorder, request)
	var response p5ExtensionGraphQLResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode GraphQL status=%d body=%q: %v", recorder.Code, recorder.Body.String(), err)
	}
	return response
}

func (harness *nestedWritesHarness) seedUser(t *testing.T, id golem.UUID, name string) {
	t.Helper()
	U := nestedwrites.Users
	if _, err := harness.app.System().Users.Create(context.Background(), U.Create(U.ID.Create(id), U.Name.Create(name))); err != nil {
		t.Fatal(err)
	}
}

func (harness *nestedWritesHarness) attachment(t *testing.T, id golem.UUID) (owner golem.UUID, verified bool, found bool) {
	t.Helper()
	A := nestedwrites.Attachments
	rows, err := harness.app.System().Attachments.FindMany(context.Background(), golem.Where(A.ID.Eq(id)), golem.Select[nestedwrites.Attachment](A.UserID, A.Verified))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		return golem.UUID{}, false, false
	}
	owner, _ = golem.Value(rows[0], A.UserID).Get()
	verified, _ = golem.Value(rows[0], A.Verified).Get()
	return owner, verified, true
}

func (harness *nestedWritesHarness) noteOwner(t *testing.T, id golem.UUID) golem.UUID {
	t.Helper()
	N := nestedwrites.Notes
	rows, err := harness.app.System().Notes.FindMany(context.Background(), golem.Where(N.ID.Eq(id)), golem.Select[nestedwrites.Note](N.UserID))
	if err != nil || len(rows) != 1 {
		t.Fatalf("note %s: rows=%d err=%v", id, len(rows), err)
	}
	owner, _ := golem.Value(rows[0], N.UserID).Get()
	return owner
}

func assertGraphQLValidationRefusal(t *testing.T, name string, response p5ExtensionGraphQLResponse) {
	t.Helper()
	if len(response.Errors) == 0 || response.Errors[0].Extensions["code"] != "GRAPHQL_VALIDATION_FAILED" {
		t.Errorf("%s response=%+v, want GRAPHQL_VALIDATION_FAILED", name, response)
	}
}

func TestNestedWritesClosedRelationRefusesCreateForgeAndDeleteThroughTheParent(t *testing.T) {
	harness := newNestedWritesHarness(t)
	alice, existing, forged := golem.UUID{15: 1}, golem.UUID{15: 10}, golem.UUID{15: 11}
	harness.seedUser(t, alice, "alice")
	A := nestedwrites.Attachments
	if _, err := harness.app.System().Attachments.Create(context.Background(), A.Create(A.ID.Create(existing), A.UserID.Create(alice), A.Name.Create("upload"), A.Verified.Create(false))); err != nil {
		t.Fatal(err)
	}

	create := harness.graphql(t, alice, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {attachments: {create: [{id: %q, name: "forged", verified: true}]}}) { id } }`, alice, forged))
	assertGraphQLValidationRefusal(t, "nested create", create)
	if _, _, found := harness.attachment(t, forged); found {
		t.Error("a nested create through updateUser inserted an attachment")
	}

	forge := harness.graphql(t, alice, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {attachments: {update: [{where: {ID: %q}, data: {verified: {set: true}}}]}}) { id } }`, alice, existing))
	assertGraphQLValidationRefusal(t, "nested update", forge)
	if owner, verified, found := harness.attachment(t, existing); !found || verified || owner != alice {
		t.Errorf("attachment after nested update: owner=%s verified=%t found=%t", owner, verified, found)
	}

	remove := harness.graphql(t, alice, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {attachments: {delete: [{ID: %q}]}}) { id } }`, alice, existing))
	assertGraphQLValidationRefusal(t, "nested delete", remove)
	if _, _, found := harness.attachment(t, existing); !found {
		t.Error("a nested delete through updateUser removed the attachment")
	}

	plain := harness.graphql(t, alice, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {name: {set: "alice2"}}) { id name } }`, alice))
	if len(plain.Errors) != 0 {
		t.Fatalf("an ordinary update of the parent errors=%+v", plain.Errors)
	}
}

func TestNestedWritesConnectRefusesAnotherUsersRow(t *testing.T) {
	harness := newNestedWritesHarness(t)
	alice, bob := golem.UUID{15: 1}, golem.UUID{15: 2}
	aliceNote, bobNote := golem.UUID{15: 20}, golem.UUID{15: 21}
	harness.seedUser(t, alice, "alice")
	harness.seedUser(t, bob, "bob")
	N := nestedwrites.Notes
	for note, owner := range map[golem.UUID]golem.UUID{aliceNote: alice, bobNote: bob} {
		if _, err := harness.app.System().Notes.Create(context.Background(), N.Create(N.ID.Create(note), N.UserID.Create(owner), N.Body.Create("note"))); err != nil {
			t.Fatal(err)
		}
	}

	own := harness.graphql(t, bob, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {notes: {connect: [{ID: %q}]}}) { id } }`, bob, bobNote))
	if len(own.Errors) != 0 {
		t.Fatalf("connecting the caller's own note errors=%+v", own.Errors)
	}
	stolen := harness.graphql(t, bob, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {notes: {connect: [{ID: %q}]}}) { id } }`, bob, aliceNote))
	if len(stolen.Errors) == 0 || stolen.Errors[0].Extensions["code"] != "NOT_FOUND" {
		t.Errorf("bob connecting alice's note response=%+v, want NOT_FOUND", stolen)
	}
	if owner := harness.noteOwner(t, aliceNote); owner != alice {
		t.Errorf("alice's note now belongs to %s", owner)
	}
	create := harness.graphql(t, bob, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {notes: {create: [{id: %q, body: "forged"}]}}) { id } }`, bob, golem.UUID{15: 22}))
	assertGraphQLValidationRefusal(t, "create through nested=connect", create)
}

func TestNestedWritesClosedRelationRefusesRelinkingAnotherUsersRow(t *testing.T) {
	harness := newNestedWritesHarness(t)
	alice, bob, folder := golem.UUID{15: 1}, golem.UUID{15: 2}, golem.UUID{15: 30}
	harness.seedUser(t, alice, "alice")
	harness.seedUser(t, bob, "bob")
	F := nestedwrites.Folders
	if _, err := harness.app.System().Folders.Create(context.Background(), F.Create(F.ID.Create(folder), F.UserID.Create(alice), F.Name.Create("alice's"))); err != nil {
		t.Fatal(err)
	}
	relink := harness.graphql(t, bob, fmt.Sprintf(`mutation { updateUser(where: {ID: %q}, data: {folders: {connect: [{ID: %q}]}}) { id } }`, bob, folder))
	assertGraphQLValidationRefusal(t, "nested connect of another user's folder", relink)
	rows, err := harness.app.System().Folders.FindMany(context.Background(), golem.Where(F.ID.Eq(folder)), golem.Select[nestedwrites.Folder](F.UserID))
	if err != nil || len(rows) != 1 {
		t.Fatalf("folder rows=%d err=%v", len(rows), err)
	}
	if owner, _ := golem.Value(rows[0], F.UserID).Get(); owner != alice {
		t.Fatalf("alice's folder now belongs to %s", owner)
	}
}
