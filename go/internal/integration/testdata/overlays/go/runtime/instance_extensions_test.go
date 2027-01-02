package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	golemgraphql "github.com/eleven-am/golem/go/graphql"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/physical"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
	providerapi "github.com/eleven-am/golem/go/provider"
	golemruntime "github.com/eleven-am/golem/go/runtime"
	"github.com/eleven-am/golem/go/runtime/testdata/instanceextensions"
	"github.com/gorilla/websocket"
	"github.com/jmoiron/sqlx"
)

func TestInstanceExtensionFixtureRegeneratesByteIdentically(t *testing.T) {
	moduleRoot := p5ExtensionModuleRoot(t)
	directory := filepath.Join(moduleRoot, "runtime", "testdata", "instanceextensions")
	result, err := pipeline.Build(context.Background(), pipeline.Request{
		Compile:    compile.Config{Dir: directory, Pattern: ".", Root: "DefineSchema"},
		AppPackage: modelcodegen.PackageSpec{ImportPath: "github.com/eleven-am/golem/go/runtime/testdata/instanceextensions", PackageName: "instanceextensions", Directory: directory},
		Lowerers:   []physical.Lowerer{testproviders.SQLite()},
	})
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for path, content := range p5ExtensionArtifactMap(result) {
		if !strings.HasPrefix(path, "runtime/testdata/instanceextensions/") {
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

type instanceExtensionFixture struct {
	database  *sqlx.DB
	handle    *providerapi.Database
	transport events.EventTransport
}

func newInstanceExtensionFixture(t *testing.T) instanceExtensionFixture {
	t.Helper()
	ctx := context.Background()
	backend := testproviders.SQLite()
	database, err := backend.Open(ctx, "file:"+filepath.Join(t.TempDir(), "extensions.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	providers := instanceextensions.GolemGeneratedSchemaBundle().Providers()
	if len(providers) != 1 {
		t.Fatalf("fixture providers = %d, want 1", len(providers))
	}
	schema, err := physical.CanonicalDecode(providers[0].Schema().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.ApplyInitial(ctx, database, schema); err != nil {
		t.Fatal(err)
	}
	for index, row := range [][2]string{{"alpha", "one-open"}, {"alpha", "secret"}, {"alpha", "three-open"}, {"beta", "other-open"}} {
		if _, err := database.ExecContext(ctx, `INSERT INTO "users" ("id", "owner", "name") VALUES (?, ?, ?)`, index+1, row[0], row[1]); err != nil {
			t.Fatal(err)
		}
	}
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil {
		t.Fatal(err)
	}
	return instanceExtensionFixture{database: database, handle: p8AdoptTracedProviderHandle(database, p5ExtensionProviderProfile{provider: golem.SQLite}), transport: transport}
}

func instanceExtensionActor(_ context.Context, principal instanceextensions.Principal) (instanceextensions.Actor, error) {
	return instanceextensions.Actor{ID: principal.ID}, nil
}

func (fixture instanceExtensionFixture) open(t *testing.T, handlers *instanceextensions.Handlers, limits golemruntime.ReadLimits) *instanceextensions.App[instanceextensions.Principal] {
	t.Helper()
	app, err := instanceextensions.Open(context.Background(), instanceextensions.Configuration(fixture.handle, handlers, limits, fixture.transport))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func (fixture instanceExtensionFixture) runtimeConfig(t *testing.T) golemruntime.Config[instanceextensions.Principal, instanceextensions.Actor] {
	t.Helper()
	bindings, err := instanceextensions.GolemGeneratedApplicationBindings()
	if err != nil {
		t.Fatal(err)
	}
	descriptors, err := instanceextensions.GolemGeneratedApplicationDescriptors()
	if err != nil {
		t.Fatal(err)
	}
	registry, err := instanceextensions.GolemGeneratedApplicationEventRegistry()
	if err != nil {
		t.Fatal(err)
	}
	factories, err := instanceextensions.GolemGeneratedApplicationEventFactories()
	if err != nil {
		t.Fatal(err)
	}
	return golemruntime.Config[instanceextensions.Principal, instanceextensions.Actor]{
		Database: fixture.handle, Bundle: instanceextensions.GolemGeneratedSchemaBundle(), Bindings: bindings, Descriptors: descriptors, ResolvePrincipal: instanceExtensionActor,
		EventRegistry: registry, EventFactories: factories, EventTransport: fixture.transport, ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
	}
}

func TestInstanceExtensionsRequireReceiversAtGeneratedAndRuntimeStartup(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	if _, err := instanceextensions.Open(context.Background(), instanceextensions.Config[instanceextensions.Principal]{Database: fixture.handle, ResolvePrincipal: instanceExtensionActor}); err == nil {
		t.Fatal("generated Open accepted a missing required extension receiver")
	}
	if _, err := golemruntime.Open(context.Background(), fixture.runtimeConfig(t)); err == nil || !strings.Contains(err.Error(), "P5_EXTENSION_BINDING") {
		t.Fatalf("runtime Open missing-binding error = %v", err)
	}
}

func TestInstanceExtensionsRejectMethodExpressionCatalogAtRuntimeStartup(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	declarations := []any{
		(*instanceextensions.Handlers).Greeting,
		(*instanceextensions.Handlers).Rename,
		(*instanceextensions.Handlers).RenameInTx,
		(*instanceextensions.Handlers).ScopedGreeting,
		(*instanceextensions.Handlers).ScopedBatchGreeting,
	}
	bindings := make([]golem.RuntimeExtensionBinding, 0, len(declarations))
	for _, declaration := range declarations {
		binding, err := golem.RuntimeBindExtension(declaration, declaration)
		if err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, binding)
	}
	catalog, err := golem.RuntimeExtensionBindingsOf(declarations, bindings...)
	if err != nil {
		t.Fatal(err)
	}
	config := fixture.runtimeConfig(t)
	config.ExtensionBindings = catalog
	if _, err := golemruntime.Open(context.Background(), config); err == nil || !strings.Contains(err.Error(), "P5_EXTENSION_BINDING") {
		t.Fatalf("runtime Open method-expression catalog error = %v", err)
	}
}

func TestInstanceExtensionsKeepTwoApplicationsAndCanonicalOperationGrantsSeparate(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	ctx := context.Background()
	first := fixture.open(t, &instanceextensions.Handlers{Prefix: "first"}, golemruntime.ReadLimits{})
	second := fixture.open(t, &instanceextensions.Handlers{Prefix: "second"}, golemruntime.ReadLimits{})
	for _, test := range []struct {
		app    *instanceextensions.App[instanceextensions.Principal]
		prefix string
	}{{first, "first"}, {second, "second"}, {first, "first"}} {
		app, prefix := test.app, test.prefix
		caller, err := app.ForPrincipal(ctx, instanceextensions.Principal{ID: "alpha"})
		if err != nil {
			t.Fatal(err)
		}
		value, err := instanceextensions.Query(ctx, caller, (*instanceextensions.Handlers)(nil).Greeting, instanceextensions.GreetingArgs{Text: "direct"})
		if err != nil || value != prefix+":alpha:direct" {
			t.Fatalf("direct query = %q, err=%v", value, err)
		}
		if _, err := caller.Users.Update(ctx, instanceextensions.Users.ByID.Value(1), instanceextensions.Users.Update(instanceextensions.Users.Name.Set("unscoped-open"))); err == nil {
			t.Fatal("ordinary caller inherited operation update grants")
		}
		value, err = instanceextensions.Mutate(ctx, caller, (*instanceextensions.Handlers)(nil).Rename, instanceextensions.RenameArgs{ID: 1, Name: "mutate-open"})
		if err != nil || value != prefix {
			t.Fatalf("direct mutation = %q, err=%v", value, err)
		}
		if err := caller.Transaction(ctx, func(tx *instanceextensions.CallerTx[instanceextensions.Principal]) error {
			value, err := instanceextensions.Run(ctx, tx, (*instanceextensions.Handlers)(nil).RenameInTx, instanceextensions.RenameArgs{ID: 1, Name: "tx-open"})
			if err == nil && value != prefix {
				return fmt.Errorf("transaction receiver = %q, want %q", value, prefix)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var stored string
		if err := fixture.database.GetContext(ctx, &stored, `SELECT "name" FROM "users" WHERE "id" = 1`); err != nil {
			t.Fatal(err)
		}
		if stored != prefix+":tx-open" {
			t.Fatalf("stored name = %q", stored)
		}
		response := executeInstanceExtensionGraphQL(t, ctx, app, "alpha", `{ greeting(text: "http") }`)
		if len(response.Errors) != 0 || response.Data["greeting"] != prefix+":alpha:http" {
			t.Fatalf("HTTP query = %#v", response)
		}
		response = executeInstanceExtensionGraphQL(t, ctx, app, "alpha", `mutation { rename(id: "1", name: "http-open") }`)
		if len(response.Errors) != 0 || response.Data["rename"] != prefix {
			t.Fatalf("HTTP mutation = %#v", response)
		}
		if _, err := caller.Users.Update(ctx, instanceextensions.Users.ByID.Value(1), instanceextensions.Users.Update(instanceextensions.Users.Name.Set("after-open"))); err == nil {
			t.Fatal("operation grants survived the invocation")
		}
	}
}

func TestInstanceExtensionsKeepConcurrentApplicationsAndPrincipalsSeparate(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	ctx := context.Background()
	first := fixture.open(t, &instanceextensions.Handlers{Prefix: "first"}, golemruntime.ReadLimits{})
	second := fixture.open(t, &instanceextensions.Handlers{Prefix: "second"}, golemruntime.ReadLimits{})
	type queryCall struct {
		caller *instanceextensions.Caller[instanceextensions.Principal]
		want   string
	}
	var calls []queryCall
	for _, application := range []struct {
		app    *instanceextensions.App[instanceextensions.Principal]
		prefix string
	}{{first, "first"}, {second, "second"}} {
		for _, principal := range []string{"alpha", "beta"} {
			caller, err := application.app.ForPrincipal(ctx, instanceextensions.Principal{ID: principal})
			if err != nil {
				t.Fatal(err)
			}
			calls = append(calls, queryCall{caller: caller, want: application.prefix + ":" + principal + ":concurrent"})
		}
	}
	type queryResult struct {
		got, want string
		err       error
	}
	const repetitions = 16
	queryContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	results := make(chan queryResult, len(calls)*repetitions)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for _, call := range calls {
		workers.Add(1)
		go func(call queryCall) {
			defer workers.Done()
			<-start
			for range repetitions {
				got, err := instanceextensions.Query(queryContext, call.caller, (*instanceextensions.Handlers)(nil).Greeting, instanceextensions.GreetingArgs{Text: "concurrent"})
				results <- queryResult{got: got, want: call.want, err: err}
			}
		}(call)
	}
	close(start)
	finished := make(chan struct{})
	go func() { workers.Wait(); close(results); close(finished) }()
	select {
	case <-finished:
	case <-queryContext.Done():
		t.Fatal("concurrent public queries did not complete within their execution deadline")
	}
	count := 0
	for result := range results {
		count++
		if result.err != nil || result.got != result.want {
			t.Errorf("concurrent query = %q, err=%v; want %q", result.got, result.err, result.want)
		}
	}
	if count != len(calls)*repetitions {
		t.Fatalf("completed queries = %d, want %d", count, len(calls)*repetitions)
	}
}

func TestReadScopeNativePublicReadsAndAnalyticsKeepCallerAuthorization(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	handlers := &instanceextensions.Handlers{Prefix: "native"}
	declarations := []struct{ canonical, invoke any }{
		{new(instanceextensions.Handlers).Greeting, handlers.Greeting},
		{new(instanceextensions.Handlers).Rename, handlers.Rename},
		{new(instanceextensions.Handlers).RenameInTx, handlers.RenameInTx},
		{new(instanceextensions.Handlers).ScopedGreeting, handlers.ScopedGreeting},
		{new(instanceextensions.Handlers).ScopedBatchGreeting, handlers.ScopedBatchGreeting},
	}
	bindings := make([]golem.RuntimeExtensionBinding, 0, len(declarations))
	expected := make([]any, 0, len(declarations))
	for _, declaration := range declarations {
		binding, err := golem.RuntimeBindExtension(declaration.canonical, declaration.invoke)
		if err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, binding)
		expected = append(expected, declaration.canonical)
	}
	catalog, err := golem.RuntimeExtensionBindingsOf(expected, bindings...)
	if err != nil {
		t.Fatal(err)
	}
	config := fixture.runtimeConfig(t)
	config.ExtensionBindings = catalog
	ctx := context.Background()
	app, err := golemruntime.Open(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	caller, err := app.ForPrincipal(ctx, instanceextensions.Principal{ID: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	scope, err := golemruntime.NewReadScope(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	descriptor := instanceextensions.GolemGeneratedUserDescriptor
	users := instanceextensions.Users
	count, err := golemruntime.ReadScopeCount(ctx, scope, descriptor)
	if err != nil || count != 3 {
		t.Fatalf("scoped count = %d, err=%v; want 3", count, err)
	}
	first, found, err := golemruntime.ReadScopeFindFirst(ctx, scope, descriptor, users.OrderBy(users.ID.Asc()), users.Select(users.ID))
	if err != nil || !found {
		t.Fatalf("scoped first found=%v, err=%v", found, err)
	}
	if id, present := golem.Value(first, users.ID).Get(); !present || id != 1 {
		t.Fatalf("scoped first ID=%d, present=%v", id, present)
	}
	row, err := golemruntime.ReadScopeFindUnique(ctx, scope, descriptor, users.ByID.Value(2), users.Select(users.ID, users.Name))
	if err != nil {
		t.Fatal(err)
	}
	if id, present := golem.Value(row, users.ID).Get(); !present || id != 2 {
		t.Fatalf("scoped unique ID=%d, present=%v", id, present)
	}
	if golem.Value(row, users.Name).State() != golem.ReadNull {
		t.Fatal("scoped unique read revealed a masked name")
	}
	if _, err := golemruntime.ReadScopeFindUnique(ctx, scope, descriptor, users.ByID.Value(4)); err == nil {
		t.Fatal("scoped unique read exposed another principal's row")
	} else {
		var public *golem.Error
		if !errors.As(err, &public) || public.Code != golem.CodeNotFound {
			t.Fatalf("scoped unique denied-row error = %v; want NOT_FOUND", err)
		}
	}
	total := users.CountAll()
	aggregate, err := golemruntime.ReadScopeAggregate(ctx, scope, descriptor, users.Aggregate(users.AggregateSelect(total)))
	if err != nil {
		t.Fatal(err)
	}
	if value, present := golem.AggregateValue(aggregate, total).Get(); !present || value != 3 {
		t.Fatalf("scoped aggregate=%d, present=%v; want 3", value, present)
	}
}

func TestInstanceExtensionsPublicCustomRegistryUsesTheApplicationReceiver(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	app := fixture.open(t, &instanceextensions.Handlers{Prefix: "registry"}, golemruntime.ReadLimits{})
	caller, err := app.ForPrincipal(context.Background(), instanceextensions.Principal{ID: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	bundle := instanceextensions.GolemGeneratedSchemaBundle()
	var contract compilerir.ContractIR
	if err := json.Unmarshal(bundle.Contract().Bytes(), &contract); err != nil {
		t.Fatal(err)
	}
	bindings := make([]golemgraphql.CustomBinding, 0, len(contract.CustomOperations))
	for _, operation := range contract.CustomOperations {
		spec := golemgraphql.CustomBindingSpec{ExtensionID: string(operation.ExtensionID), ResolverPackage: operation.Resolver.PackagePath, ResolverName: operation.Resolver.Name}
		var binding golemgraphql.CustomBinding
		if operation.Operation == compilerir.CustomOperationQuery {
			binding, err = golemgraphql.BindGeneratedCustomQueryContract(bundle, spec, (*instanceextensions.Handlers)(nil).Greeting)
		} else {
			binding, err = golemgraphql.BindGeneratedCustomMutationContract(bundle, spec, (*instanceextensions.Handlers)(nil).Rename)
		}
		if err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, binding)
	}
	registry, err := golemgraphql.NewCustomRegistry(bundle, bindings...)
	if err != nil {
		t.Fatal(err)
	}
	execution, err := registry.ForCaller(caller)
	if err != nil {
		t.Fatal(err)
	}
	result, err := execution.Execute(context.Background(), golemgraphql.CustomQuery, "greeting", map[string]any{"text": "direct"})
	if err != nil || result.Value() != "registry:alpha:direct" {
		t.Fatalf("public registry query=%#v, err=%v", result.Value(), err)
	}
	result, err = execution.Execute(context.Background(), golemgraphql.CustomMutation, "rename", map[string]any{"id": int64(1), "name": "registry-open"})
	if err != nil || result.Value() != "registry" {
		t.Fatalf("public registry mutation=%#v, err=%v", result.Value(), err)
	}
}

func TestScopedComputedParentsKeepMasksCallerPoliciesHooksBatchingAndExecutionLifetime(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	for _, prefix := range []string{"first", "second"} {
		handlers := &instanceextensions.Handlers{Prefix: prefix}
		app := fixture.open(t, handlers, golemruntime.ReadLimits{})
		var hooks atomic.Int64
		ctx := golem.RuntimeContextWithActor(context.WithValue(context.Background(), instanceextensions.HookCountKey{}, &hooks), instanceextensions.Actor{ID: "beta"})
		for pass := 0; pass < 2; pass++ {
			response := executeInstanceExtensionGraphQL(t, ctx, app, "alpha", `{ users(orderBy: [{id: asc}], first: 10) { items { id scopedGreeting scopedBatchGreeting } } }`)
			if len(response.Errors) != 0 {
				t.Fatalf("scoped computed errors=%#v", response.Errors)
			}
			rows := p5ExtensionRows(t, p5ExtensionObject(t, response.Data["users"])["items"])
			if len(rows) != 3 {
				t.Fatalf("authorized users = %d, want 3", len(rows))
			}
			for index, name := range []string{"one-open", "masked", "three-open"} {
				want := fmt.Sprintf("%s:alpha:%s:3", prefix, name)
				if rows[index]["scopedGreeting"] != want || rows[index]["scopedBatchGreeting"] != want {
					t.Fatalf("authorized scoped parent=%#v, want %q", rows[index], want)
				}
				if _, leaked := rows[index]["name"]; leaked {
					t.Fatal("computed dependency leaked into the public result")
				}
			}
		}
		scopes, batches, withheld := handlers.ReadEvidence()
		if !withheld || !reflect.DeepEqual(batches, []int{2, 1, 2, 1}) || hooks.Load() <= 2 {
			t.Fatalf("withheld=%v batches=%v native hooks=%d", withheld, batches, hooks.Load())
		}
		for _, scope := range scopes {
			if _, err := scope.Users.Count(context.Background()); err == nil {
				t.Fatal("retained computed scope accepted a read after its execution ended")
			}
			if _, err := scope.Users.FindMany(context.Background(), instanceextensions.Users.Take(1)); err == nil {
				t.Fatal("retained computed scope accepted FindMany after its execution ended")
			}
		}
		if _, possible := any(scopes[0].Users).(interface {
			Create(context.Context, instanceextensions.UserCreateInput, ...golem.Projection[instanceextensions.User]) (golem.Row[instanceextensions.User], error)
		}); possible {
			t.Fatal("read-only client also exposes mutations")
		}
	}
}

func TestScopedComputedReadsRetainNativeReadLimits(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	app := fixture.open(t, &instanceextensions.Handlers{Prefix: "limited"}, golemruntime.ReadLimits{MaxTake: 2})
	response := executeInstanceExtensionGraphQL(t, context.Background(), app, "alpha", `{ users(first: 1) { items { id scopedBatchGreeting } } }`)
	if len(response.Errors) != 1 || response.Errors[0].Extensions["code"] != "LIMIT_EXCEEDED" {
		t.Fatalf("computed read did not return the native read limit: %#v", response.Errors)
	}
}

type instanceSubscriptionTransport struct {
	events.EventTransport
	subscribed chan struct{}
	once       sync.Once
}

func (transport *instanceSubscriptionTransport) TransportCapabilities() events.TransportCapabilities {
	return events.CapabilitiesOf(transport.EventTransport)
}

func (transport *instanceSubscriptionTransport) TransportAvailable() bool {
	return events.AvailabilityOf(transport.EventTransport)
}

func (transport *instanceSubscriptionTransport) Subscribe(ctx context.Context, request events.Subscription) (events.Stream, error) {
	stream, err := transport.EventTransport.Subscribe(ctx, request)
	if err == nil {
		transport.once.Do(func() { close(transport.subscribed) })
	}
	return stream, err
}

func TestScopedComputedSubscriptionRefreshesActorForEachFrame(t *testing.T) {
	fixture := newInstanceExtensionFixture(t)
	transport := &instanceSubscriptionTransport{EventTransport: fixture.transport, subscribed: make(chan struct{})}
	handlers := &instanceextensions.Handlers{Prefix: "event"}
	var label atomic.Value
	label.Store("initial")
	config := instanceextensions.Configuration(fixture.handle, handlers, golemruntime.ReadLimits{}, transport)
	config.ResolvePrincipal = func(context.Context, instanceextensions.Principal) (instanceextensions.Actor, error) {
		return instanceextensions.Actor{ID: "alpha", Label: label.Load().(string)}, nil
	}
	app, err := instanceextensions.Open(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	server, err := app.GraphQL(instanceextensions.GraphQLConfig[instanceextensions.Principal]{PrincipalFromContext: func(context.Context) (instanceextensions.Principal, bool) {
		return instanceextensions.Principal{ID: "session"}, true
	}, ReportInternalError: func(_ context.Context, err error) { t.Errorf("unexpected GraphQL internal error: %v", err) }})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	host := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithTimeout(request.Context(), time.Minute)
		defer cancel()
		handler.ServeHTTP(writer, request.WithContext(ctx))
	}))
	defer host.Close()
	publisherContext, cancelPublisher := context.WithCancel(context.Background())
	publisher := make(chan error, 1)
	go func() { publisher <- app.RunEventPublisher(publisherContext) }()
	defer func() {
		cancelPublisher()
		select {
		case <-publisher:
		case <-time.After(5 * time.Second):
			t.Error("owned event publisher did not stop")
		}
	}()
	connection, _, err := (&websocket.Dialer{Subprotocols: []string{"graphql-transport-ws"}}).Dial("ws"+strings.TrimPrefix(host.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Errorf("owned GraphQL shutdown: %v", err)
		}
	}()
	bundle := instanceextensions.GolemGeneratedSchemaBundle()
	var contract compilerir.ContractIR
	if err := json.Unmarshal(bundle.Contract().Bytes(), &contract); err != nil {
		t.Fatal(err)
	}
	handshake := map[string]any{"protocol": 1, "contract": bundle.Contract().Fingerprint().String(), "manifestVersion": contract.RequiredClientManifestVersion(), "capabilities": append([]string{}, contract.RequiredClientCapabilities()...)}
	if err := connection.WriteJSON(map[string]any{"type": "connection_init", "payload": map[string]any{"golem": handshake}}); err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := connection.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	if frame.Type != "connection_ack" {
		t.Fatalf("connection frame=%s %s", frame.Type, frame.Payload)
	}
	if err := connection.WriteJSON(map[string]any{"id": "events", "type": "subscribe", "payload": map[string]any{"query": `subscription { userEvents { entity { id scopedGreeting scopedBatchGreeting } } }`}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-transport.subscribed:
	case <-time.After(5 * time.Second):
		if err := connection.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := connection.ReadJSON(&frame); err != nil {
			t.Fatalf("native event subscription did not start: %v", err)
		}
		t.Fatalf("native event subscription did not start: %s %s", frame.Type, frame.Payload)
	}
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := connection.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	var acknowledgement struct {
		Data       json.RawMessage `json:"data"`
		Extensions struct {
			Golem struct {
				Live bool `json:"live"`
			} `json:"golem"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal(frame.Payload, &acknowledgement); err != nil {
		t.Fatal(err)
	}
	if frame.Type != "next" || string(acknowledgement.Data) != "null" || !acknowledgement.Extensions.Golem.Live {
		t.Fatalf("operation acknowledgement=%s %s", frame.Type, frame.Payload)
	}
	for _, event := range []struct {
		label      string
		id         int64
		name, want string
	}{
		{"first", 1, "first-event-open", "event:first:first-event-open:3"},
		{"second", 1, "second-event-open", "event:second:second-event-open:3"},
	} {
		label.Store(event.label)
		if _, err := app.System().Users.Update(context.Background(), instanceextensions.Users.ByID.Value(event.id), instanceextensions.Users.Update(instanceextensions.Users.Name.Set(event.name))); err != nil {
			t.Fatal(err)
		}
		if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := connection.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type != "next" {
			t.Fatalf("event %s frame=%s %s", event.label, frame.Type, frame.Payload)
		}
		var response p5ExtensionGraphQLResponse
		if err := json.Unmarshal(frame.Payload, &response); err != nil {
			t.Fatal(err)
		}
		if len(response.Errors) != 0 {
			t.Fatalf("event errors=%#v", response.Errors)
		}
		root := p5ExtensionObject(t, response.Data["userEvents"])
		entity := p5ExtensionObject(t, root["entity"])
		if entity["scopedGreeting"] != event.want || entity["scopedBatchGreeting"] != event.want {
			t.Fatalf("event scoped data=%#v, want %q", entity, event.want)
		}
		scopes, _, _ := handlers.ReadEvidence()
		for _, scope := range scopes {
			if _, err := scope.Users.Count(context.Background()); err == nil {
				t.Fatal("an earlier event frame kept its read scope alive")
			}
		}
	}
}

func executeInstanceExtensionGraphQL(t *testing.T, ctx context.Context, app *instanceextensions.App[instanceextensions.Principal], owner, query string) p5ExtensionGraphQLResponse {
	t.Helper()
	server, err := app.GraphQL(instanceextensions.GraphQLConfig[instanceextensions.Principal]{PrincipalFromContext: func(context.Context) (instanceextensions.Principal, bool) {
		return instanceextensions.Principal{ID: owner}, true
	}, ReportInternalError: func(_ context.Context, err error) { t.Errorf("unexpected GraphQL internal error: %v", err) }})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	var decoded p5ExtensionGraphQLResponse
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("GraphQL decode: %v: %s", err, response.Body.String())
	}
	return decoded
}
