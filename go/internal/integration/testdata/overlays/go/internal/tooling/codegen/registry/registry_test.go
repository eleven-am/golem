package registry

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/physical"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/provider"
	"github.com/eleven-am/golem/go/runtime/testdata/p10operations"
)

func TestEmitShellMatchesFinalCallerABI(t *testing.T) {
	actor := ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Actor"}
	model := ir.ModelIR{
		FormatVersion: ir.ModelFormatVersion,
		Schema: ir.SchemaIdentityIR{
			ID: "example.test/schema", StableName: "test", PackagePath: "example.test/app", RootFunction: "DefineSchema", Actor: actor,
		},
		Models: []ir.ModelDeclIR{
			{
				ID: "example.test/User", CanonicalIdentity: "example.test/User",
				Go: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "User"}, LogicalName: "User",
			},
			{
				ID: "example.test/AuditLog", CanonicalIdentity: "example.test/AuditLog",
				Go: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "AuditLog"}, LogicalName: "AuditLog",
			},
		},
	}
	contract := ir.ContractIR{FormatVersion: ir.ContractFormatVersion}
	modelFingerprint, err := ir.ModelFingerprint(model)
	if err != nil {
		t.Fatal(err)
	}
	contractFingerprint, err := ir.ContractFingerprint(contract)
	if err != nil {
		t.Fatal(err)
	}
	app := modelcodegen.PackageSpec{ImportPath: "example.test/app", PackageName: "app"}
	final, err := Emit(Request{
		AppPackage: app, ModelPackages: []modelcodegen.PackageSpec{app}, Actor: actor,
		GenerationDigest: strings.Repeat("0", 64), GeneratorVersion: "test-generator", TemplateABIVersion: "test-template",
		Schema: SchemaInput{Model: model, Contract: contract, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint},
	})
	if err != nil {
		t.Fatal(err)
	}
	shell, err := EmitShell(ShellRequest{AppPackage: app, Actor: actor, Model: model})
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := EmitShell(ShellRequest{AppPackage: app, Actor: actor, Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(shell.Source, repeated.Source) {
		t.Fatal("registry bootstrap is not deterministic")
	}
	want := callerABI(t, final.Source)
	got := callerABI(t, shell.Source)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("registry bootstrap caller ABI differs from final registry\nbootstrap: %v\nfinal:     %v\n\n%s", got, want, shell.Source)
	}
	wantSystem := systemEscapeABI(t, final.Source)
	gotSystem := systemEscapeABI(t, shell.Source)
	if fmt.Sprint(gotSystem) != fmt.Sprint(wantSystem) {
		t.Fatalf("registry bootstrap system-escape ABI differs from final registry\nbootstrap: %v\nfinal:     %v\n\n%s", gotSystem, wantSystem, shell.Source)
	}
	readScopeType := func(name string) bool { return strings.HasPrefix(name, "ReadScope") }
	wantReadScope := registryABI(t, final.Source, readScopeType, func(string) bool { return false })
	gotReadScope := registryABI(t, shell.Source, readScopeType, func(string) bool { return false })
	if fmt.Sprint(gotReadScope) != fmt.Sprint(wantReadScope) {
		t.Fatalf("registry bootstrap read scope ABI differs from final registry\nbootstrap: %v\nfinal: %v", gotReadScope, wantReadScope)
	}
	wantExports := []string{"func SystemEscape", "type Caller", "type CallerAuditLogClient", "type CallerTx", "type CallerTxAuditLogClient", "type CallerTxUserClient", "type CallerUserClient", "type ReadScope", "type ReadScopeAuditLogClient", "type ReadScopeUserClient", "type SystemTx", "type SystemTxAuditLogClient", "type SystemTxUserClient"}
	if gotExports := registryTopLevelExports(t, shell.Source); fmt.Sprint(gotExports) != fmt.Sprint(wantExports) {
		t.Fatalf("registry bootstrap exposed unexpected top-level declarations\ngot:  %v\nwant: %v\n\n%s", gotExports, wantExports, shell.Source)
	}
	assertRegistryShellClosed(t, shell.Source, []string{"context", modelcodegen.DefaultGolemImportPath, strings.TrimSuffix(modelcodegen.DefaultGolemImportPath, "/golem") + "/queryplan", strings.TrimSuffix(modelcodegen.DefaultGolemImportPath, "/golem") + "/queue"})
	for _, forbidden := range []string{"System[", "App", "Config", "sqlx", "database/sql", "golemruntime", " runtime ", " DB ", " Tx "} {
		if bytes.Contains(shell.Source, []byte(forbidden)) {
			t.Fatalf("registry bootstrap leaked forbidden capability %q:\n%s", forbidden, shell.Source)
		}
	}
}

func assertRegistryShellClosed(t *testing.T, source []byte, wantImports []string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "registry.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	var imports []string
	for _, item := range file.Imports {
		path, err := strconv.Unquote(item.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		imports = append(imports, path)
	}
	sort.Strings(imports)
	sort.Strings(wantImports)
	if fmt.Sprint(imports) != fmt.Sprint(wantImports) {
		t.Fatalf("registry bootstrap import capability differs: got %v want %v", imports, wantImports)
	}
	for _, declaration := range file.Decls {
		switch value := declaration.(type) {
		case *ast.GenDecl:
			for _, spec := range value.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if !callerTypeName(typeSpec.Name.Name) && !systemTxTypeName(typeSpec.Name.Name) && !strings.HasPrefix(typeSpec.Name.Name, "ReadScope") {
					t.Fatalf("registry bootstrap contains type %s outside the caller and system-escape surfaces", typeSpec.Name.Name)
				}
				structure, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					t.Fatalf("registry bootstrap type %s is not a struct", typeSpec.Name.Name)
				}
				if !registryShellStanceRoot(typeSpec.Name.Name) && len(structure.Fields.List) != 0 {
					t.Fatalf("registry bootstrap client %s contains capabilities", typeSpec.Name.Name)
				}
				for _, field := range structure.Fields.List {
					if len(field.Names) == 0 {
						t.Fatalf("registry bootstrap %s contains embedded capability %s", typeSpec.Name.Name, registryExpr(t, field.Type))
					}
					for _, name := range field.Names {
						if !ast.IsExported(name.Name) {
							t.Fatalf("registry bootstrap %s contains hidden capability %s", typeSpec.Name.Name, name.Name)
						}
					}
				}
			}
		case *ast.FuncDecl:
			if value.Recv == nil && value.Name.Name != "SystemEscape" {
				t.Fatalf("registry bootstrap contains package function %s", value.Name.Name)
			}
		}
	}
}

func registryShellStanceRoot(name string) bool {
	return name == "Caller" || name == "CallerTx" || name == "SystemTx" || name == "ReadScope"
}

func callerABI(t *testing.T, source []byte) []string {
	t.Helper()
	return registryABI(t, source, callerTypeName, func(string) bool { return false })
}

func systemEscapeABI(t *testing.T, source []byte) []string {
	t.Helper()
	return registryABI(t, source, systemTxTypeName, func(name string) bool { return name == "SystemEscape" })
}

func registryABI(t *testing.T, source []byte, includeType, includeFunction func(string) bool) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "registry.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for _, declaration := range file.Decls {
		switch value := declaration.(type) {
		case *ast.GenDecl:
			for _, spec := range value.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok || !includeType(typeSpec.Name.Name) {
					continue
				}
				result = append(result, "type "+typeSpec.Name.Name+registryTypeParameters(t, typeSpec.TypeParams))
				structure, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					t.Fatalf("%s is not a struct", typeSpec.Name.Name)
				}
				for _, field := range structure.Fields.List {
					for _, name := range field.Names {
						if ast.IsExported(name.Name) {
							result = append(result, "field "+typeSpec.Name.Name+"."+name.Name+" "+registryExpr(t, field.Type))
						}
					}
				}
			}
		case *ast.FuncDecl:
			if value.Recv == nil {
				if includeFunction(value.Name.Name) {
					result = append(result, "func "+value.Name.Name+registryTypeParameters(t, value.Type.TypeParams)+registryFieldList(t, value.Type.Params)+" "+registryFieldList(t, value.Type.Results))
				}
				continue
			}
			if len(value.Recv.List) != 1 {
				continue
			}
			receiver := registryExpr(t, value.Recv.List[0].Type)
			base := strings.TrimPrefix(receiver, "*")
			if index := strings.IndexByte(base, '['); index >= 0 {
				base = base[:index]
			}
			if !includeType(base) {
				continue
			}
			result = append(result, "method "+receiver+"."+value.Name.Name+registryFieldList(t, value.Type.Params)+" "+registryFieldList(t, value.Type.Results))
		}
	}
	sort.Strings(result)
	return result
}

func callerTypeName(name string) bool {
	return name == "Caller" || name == "CallerTx" || strings.HasPrefix(name, "Caller") && strings.HasSuffix(name, "Client")
}

func systemTxTypeName(name string) bool {
	return name == "SystemTx" || strings.HasPrefix(name, "SystemTx") && strings.HasSuffix(name, "Client")
}

func registryTypeParameters(t *testing.T, fields *ast.FieldList) string {
	t.Helper()
	if fields == nil {
		return ""
	}
	value := registryFieldList(t, fields)
	return "[" + strings.TrimSuffix(strings.TrimPrefix(value, "("), ")") + "]"
}

func registryTopLevelExports(t *testing.T, source []byte) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "registry.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for _, declaration := range file.Decls {
		switch value := declaration.(type) {
		case *ast.GenDecl:
			for _, spec := range value.Specs {
				switch item := spec.(type) {
				case *ast.TypeSpec:
					if ast.IsExported(item.Name.Name) {
						result = append(result, "type "+item.Name.Name)
					}
				case *ast.ValueSpec:
					for _, name := range item.Names {
						if ast.IsExported(name.Name) {
							result = append(result, value.Tok.String()+" "+name.Name)
						}
					}
				}
			}
		case *ast.FuncDecl:
			if value.Recv == nil && ast.IsExported(value.Name.Name) {
				result = append(result, "func "+value.Name.Name)
			}
		}
	}
	sort.Strings(result)
	return result
}

func registryFieldList(t *testing.T, fields *ast.FieldList) string {
	t.Helper()
	if fields == nil {
		return "()"
	}
	values := make([]string, 0, len(fields.List))
	for _, field := range fields.List {
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			values = append(values, registryExpr(t, field.Type))
		}
	}
	return "(" + strings.Join(values, ",") + ")"
}

func registryExpr(t *testing.T, expression ast.Expr) string {
	t.Helper()
	var result bytes.Buffer
	if err := format.Node(&result, token.NewFileSet(), expression); err != nil {
		t.Fatal(err)
	}
	return result.String()
}

func TestEmitApplicationRegistryDeterministic(t *testing.T) {
	request := completeRequest(t, Request{
		AppPackage:    modelcodegen.PackageSpec{ImportPath: "example.test/generated/app", PackageName: "app"},
		ModelPackages: []modelcodegen.PackageSpec{{ImportPath: "example.test/models/z", PackageName: "z"}, {ImportPath: "example.test/models/a", PackageName: "a"}},
		Actor:         ir.GoNamedTypeIR{PackagePath: "example.test/security", Name: "Actor"}, GenerationDigest: strings.Repeat("b", 64),
	})
	first, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	request.ModelPackages[0], request.ModelPackages[1] = request.ModelPackages[1], request.ModelPackages[0]
	second, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Source, second.Source) {
		t.Fatalf("shuffle changed registry\n%s\n%s", first.Source, second.Source)
	}
	source := string(first.Source)
	if strings.Index(source, `"example.test/models/a"`) > strings.Index(source, `"example.test/models/z"`) {
		t.Fatal("model accessors are not ordered by import path")
	}
	for _, fragment := range []string{"func golemGeneratedGenerationDigest() golem.SchemaDigest", "func GolemGeneratedApplicationBindings() (golem.ApplicationBindings[actorpkg.Actor], error)", "golem.GeneratedApplicationBindings(golemGeneratedGenerationDigest(),", "models.GolemGeneratedBindings()", "models2.GolemGeneratedBindings()", "func GolemGeneratedApplicationDescriptors() (golem.ApplicationDescriptors, error)", "golem.GeneratedApplicationDescriptors(golemGeneratedGenerationDigest(),", "models.GolemGeneratedDescriptors()", "models2.GolemGeneratedDescriptors()", "func GolemGeneratedSchemaBundle()", "*provider.Database", "Embeddings", "embedding.Registry", "Queue", "*golemruntime.QueueConfig", "Queue: config.Queue", "func (app *App[P]) RunQueueWorker", "func (app *App[P]) ReconfigureQueue", "func (app *App[P]) QueuePlan", "func (app *App[P]) Enqueue", "func (app *App[P]) QueueOperator", "func (transaction *CallerTx[P]) Enqueue", "func (transaction *SystemTx[P]) Enqueue", "func (transaction *CallerTx[P]) CancelJob", "func (transaction *SystemTx[P]) CancelJob", "ReadLimits", "MutationLimits", "EventLimits", "EventTransport", "Observer", "CDCAdapters", "ReportEventOperator", "HistoricalEventBundles", "AfterCommitError", "AuditPrincipal", "ReportScopedQuery", "engineConfig.Embeddings = config.Embeddings", "engineConfig.ReadLimits = config.ReadLimits", "engineConfig.MutationLimits = config.MutationLimits", "engineConfig.EventLimits = config.EventLimits", "engineConfig.EventTransport = config.EventTransport", "engineConfig.Observer = config.Observer", "engineConfig.CDCAdapters = config.CDCAdapters", "engineConfig.ReportEventOperator = config.ReportEventOperator", "engineConfig.AfterCommitError = config.AfterCommitError", "engineConfig.AuditPrincipal = config.AuditPrincipal", "engineConfig.ReportScopedQuery = config.ReportScopedQuery", "func (app *App[P]) RunEventPublisher", "func (app *App[P]) RefreshSemanticIndexes", "func (app *App[P]) EventCapabilities", "func (app *App[P]) EventOperator", "func (app *App[P]) EventLimits", "type CallerTx[P any] struct", "type SystemTx[P any] struct", "func (caller *Caller[P]) Transaction(", "func (system System[P]) Transaction(", "SnapshotPrincipal", "SnapshotActor", "engineConfig.SnapshotActor = config.SnapshotActor", "golemruntime.PolicyCacheConfig", "func(actorpkg.Actor) (string, bool)", "engineConfig.PolicyCache = config.PolicyCache", "engineConfig.PolicyCacheKey = config.PolicyCacheKey", "SubscriptionPrincipalKey func(P) (string, bool)", "engineConfig.SubscriptionPrincipalKey = config.SubscriptionPrincipalKey", "func (app *App[P]) InvalidatePolicies()", "Golem generation digest:"} {
		if !strings.Contains(source, fragment) {
			t.Errorf("source missing %q:\n%s", fragment, source)
		}
	}
	for _, forbidden := range []string{"DB *sqlx.DB", "Provider golem.Provider", "GolemRuntimeTestOpenRaw"} {
		if strings.Contains(source, forbidden) {
			t.Errorf("source contains forbidden legacy runtime surface %q:\n%s", forbidden, source)
		}
	}
	if strings.Contains(source, "func init(") {
		t.Fatal("registry emitted global init registration")
	}
}

func TestEmitSurfaceForwardsDependencyEvidenceForSubscriptions(t *testing.T) {
	spec := modelcodegen.PackageSpec{ImportPath: "example.test/app", PackageName: "app"}
	const modelID ir.ModelID = "10000000000000000000000000000000"
	model := ir.ModelIR{Models: []ir.ModelDeclIR{{
		ID: modelID, Go: ir.GoNamedTypeIR{PackagePath: spec.ImportPath, Name: "Item"}, LogicalName: "Item",
	}}}
	for _, subscribed := range []bool{false, true} {
		generated, err := EmitSurface(SurfaceRequest{
			AppPackage: spec, ModelPackages: []modelcodegen.PackageSpec{spec},
			Actor: ir.GoNamedTypeIR{PackagePath: spec.ImportPath, Name: "Actor"}, Model: model,
			Contract: ir.ContractIR{Models: []ir.ModelContractIR{{ModelID: modelID, Subscriptions: subscribed}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{
			"EventDependencyEvidence",
			"engineConfig.EventDependencyEvidence = config.EventDependencyEvidence",
		} {
			if strings.Contains(string(generated.Source), fragment) != subscribed {
				t.Errorf("subscriptions=%t: unexpected presence of %q", subscribed, fragment)
			}
		}
	}
}

type registryEventObserver func(observe.Observation)

func (observer registryEventObserver) ObserveGolem(_ context.Context, event observe.Observation) {
	observer(event)
}

func TestGeneratedOpenUsesCommittedKeysAndReadAfterReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	backend := testproviders.SQLite()
	pool, err := backend.Open(ctx, "file:"+filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	database := (*provider.Database)(testproviders.Adopt(pool, providerhandle.Metadata{
		Provider: golem.SQLite, MaximumOpen: 4, MaximumIdle: 4,
	}))
	t.Cleanup(func() { _ = database.Close() })
	for _, provider := range p10operations.GolemGeneratedSchemaBundle().Providers() {
		if provider.Provider() != golem.SQLite {
			continue
		}
		schema, err := physical.CanonicalDecode(provider.Schema().Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if err := backend.ApplyInitial(ctx, pool, schema); err != nil {
			t.Fatal(err)
		}
	}
	primary, unrelated, destination := golem.UUID{15: 1}, golem.UUID{15: 2}, golem.UUID{15: 3}
	for _, id := range []golem.UUID{primary, unrelated, destination} {
		if _, err := pool.ExecContext(ctx, `INSERT INTO "teams" ("id","owner") VALUES (?,?)`, id.String(), "alice"); err != nil {
			t.Fatal(err)
		}
	}
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil {
		t.Fatal(err)
	}
	evaluated := make(chan struct{}, 16)
	inviteModel := p10operations.GolemGeneratedInviteDescriptor.Metadata().ModelID()
	app, err := p10operations.Open(ctx, p10operations.Config[p10operations.Principal]{
		Database: database, EventTransport: transport, EventDependencyEvidence: true,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		AfterCommitError: func(_ context.Context, failure golem.AfterCommitFailure) {
			t.Errorf("after-commit hook failed: %v", failure)
		},
		ResolvePrincipal: func(_ context.Context, principal p10operations.Principal) (p10operations.Actor, error) {
			return p10operations.Actor{ID: principal.ID}, nil
		},
		Observer: registryEventObserver(func(value observe.Observation) {
			if value.ModelID() == inviteModel && value.Operation() == observe.OperationSubscriptionSuppression {
				select {
				case evaluated <- struct{}{}:
				default:
				}
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	teams, invites := p10operations.Teams, p10operations.Invites
	createInvite := func(id, team golem.UUID, email string) {
		t.Helper()
		if _, err := app.System().Invites.Create(ctx, invites.Create(invites.ID.Create(id), invites.TeamID.Create(team),
			invites.Owner.Create("alice"), invites.Email.Create(email), invites.Status.Create("open"))); err != nil {
			t.Fatal(err)
		}
	}
	moveInvite := func(id, team golem.UUID) {
		t.Helper()
		if _, err := app.System().Invites.Update(ctx, invites.ByID.Value(id), invites.Update(invites.TeamID.Set(team))); err != nil {
			t.Fatal(err)
		}
	}
	baselineID, unrelatedID := golem.UUID{15: 4}, golem.UUID{15: 5}
	createInvite(baselineID, primary, "baseline@example.test")
	caller, err := app.ForPrincipal(ctx, p10operations.Principal{ID: "alice", Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	pinned := teams.ID.Eq(primary).And(teams.Invites.Some(invites.Status.Eq("open")))
	ordinary, err := caller.Teams.Events(ctx, golem.EventWhere(pinned))
	if err != nil {
		t.Fatal(err)
	}
	defer ordinary.Close()
	stream, err := caller.Teams.Events(ctx, golem.EventWhere(pinned), golem.EventReadAfterReady[p10operations.Team]())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if count, err := caller.Teams.Count(ctx, golem.Where(pinned)); err != nil || count != 1 {
		t.Fatalf("fresh baseline read = %d, %v", count, err)
	}
	publisher, stop := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- app.RunEventPublisher(publisher) }()
	defer func() {
		stop()
		select {
		case err := <-result:
			if err != nil {
				t.Errorf("publisher: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("publisher did not stop")
		}
	}()
	awaitInvite := func() {
		t.Helper()
		select {
		case <-evaluated:
		case <-ctx.Done():
			t.Fatal("the invite notice was not evaluated")
		}
	}
	awaitInvite()
	awaitInvite()
	expectGeneratedDependencyResync(t, ctx, ordinary)

	createInvite(unrelatedID, unrelated, "unrelated@example.test")
	awaitInvite()
	moveInvite(unrelatedID, destination)
	awaitInvite()
	if _, err := app.System().Teams.Update(ctx, teams.ByID.Value(primary), teams.Update(teams.Owner.Set("alice"))); err != nil {
		t.Fatal(err)
	}
	event, err := stream.Recv(ctx)
	if err != nil || event.ID() != primary || event.Metadata().Action() != golem.EventUpdated {
		t.Fatalf("stream did not survive the delayed and unrelated invite notices: %v", err)
	}
	moveInvite(baselineID, destination)
	expectGeneratedDependencyResync(t, ctx, stream)
}

func expectGeneratedDependencyResync(t *testing.T, ctx context.Context, stream golem.EventStream[p10operations.TeamEvent]) {
	t.Helper()
	_, err := stream.Recv(ctx)
	code, _ := events.CodeOf(err)
	reason, _ := events.ReasonOf(err)
	if code != events.CodeSubscriptionResync || reason != events.ReasonDependencyChanged {
		t.Fatalf("expected dependency resync, got %v", err)
	}
}

func TestEmitSemanticIndexesAsTypedCallerAndSystemMethods(t *testing.T) {
	modelID := ir.ModelID("10000000000000000000000000000000")
	payload, err := semanticcontract.Encode(semanticcontract.Index{Name: "related_posts", Space: "content", Dimensions: 3, Fields: []string{"20000000000000000000000000000000"}, Metric: "cosine"})
	if err != nil {
		t.Fatal(err)
	}
	model := ir.ModelIR{FormatVersion: ir.ModelFormatVersion, Models: []ir.ModelDeclIR{{ID: modelID, CanonicalIdentity: string(modelID), Go: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Post"}, LogicalName: "Post"}}, Extensions: []ir.ProviderExtensionIR{
		{ID: "30000000000000000000000000000000", Provider: ir.SQLite, Version: 1, Owner: ir.ObjectID(modelID), Kind: semanticcontract.IndexKind, Payload: payload},
		{ID: "40000000000000000000000000000000", Provider: ir.PostgreSQL, Version: 1, Owner: ir.ObjectID(modelID), Kind: semanticcontract.IndexKind, Payload: payload},
	}}
	contract := ir.ContractIR{FormatVersion: ir.ContractFormatVersion}
	modelFingerprint, _ := ir.ModelFingerprint(model)
	contractFingerprint, _ := ir.ContractFingerprint(contract)
	file, err := Emit(Request{
		AppPackage: modelcodegen.PackageSpec{ImportPath: "example.test/app", PackageName: "app"}, ModelPackages: []modelcodegen.PackageSpec{{ImportPath: "example.test/app", PackageName: "app"}},
		Actor: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Actor"}, GenerationDigest: strings.Repeat("a", 64), GeneratorVersion: "test", TemplateABIVersion: "test",
		Schema: SchemaInput{Model: model, Contract: contract, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint},
	})
	if err != nil {
		t.Fatal(err)
	}
	source := string(file.Source)
	for _, client := range []string{"CallerPostClient", "SystemPostClient", "CallerTxPostClient", "SystemTxPostClient", "ReadScopePostClient"} {
		if !strings.Contains(source, "func (client "+client+"[P]) SearchByVectorRelatedPosts(") {
			t.Fatalf("semantic generated vector search missing for %s", client)
		}
		if !strings.Contains(source, "func (client "+client+"[P]) VectorsRelatedPosts(") {
			t.Fatalf("semantic generated vector retrieval missing for %s", client)
		}
	}
	for _, fragment := range []string{"func (client CallerPostClient[P]) SearchRelatedPosts(", "golemruntime.CallerSearch", "func (client SystemPostClient[P]) SearchRelatedPosts(", "golemruntime.SystemSearch", "func (client CallerPostClient[P]) SimilarRelatedPosts(", "golemruntime.CallerSimilar", "func (client SystemPostClient[P]) SimilarRelatedPosts(", "golemruntime.SystemSimilar", "func (client CallerTxPostClient[P]) SearchRelatedPosts(", "golemruntime.CallerTxSearch", "func (client CallerTxPostClient[P]) SimilarRelatedPosts(", "golemruntime.CallerTxSimilar", "func (client SystemTxPostClient[P]) SearchRelatedPosts(", "golemruntime.SystemTxSearch", "func (client SystemTxPostClient[P]) SimilarRelatedPosts(", "golemruntime.SystemTxSimilar", `"related_posts"`} {
		if !strings.Contains(source, fragment) {
			t.Fatalf("semantic generated surface missing %q:\n%s", fragment, source)
		}
	}
	if strings.Count(source, "SearchRelatedPosts(") != 5 || strings.Count(source, "SimilarRelatedPosts(") != 5 {
		t.Fatalf("provider definitions duplicated semantic methods:\n%s", source)
	}
}

func TestEmitFullTextIndexesAsTypedCallerAndSystemMethods(t *testing.T) {
	modelID := ir.ModelID("10000000000000000000000000000000")
	payload, err := fulltextcontract.Encode(fulltextcontract.Index{Name: "mail_content", Folding: fulltextcontract.FoldingDiacritics, Prefix: []uint8{}, Fields: []fulltextcontract.Field{{ID: "20000000000000000000000000000000", Weight: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	model := ir.ModelIR{FormatVersion: ir.ModelFormatVersion, Models: []ir.ModelDeclIR{{ID: modelID, CanonicalIdentity: string(modelID), Go: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Message"}, LogicalName: "Message"}}, Extensions: []ir.ProviderExtensionIR{
		{ID: "30000000000000000000000000000000", Provider: ir.SQLite, Version: 1, Owner: ir.ObjectID(modelID), Kind: fulltextcontract.IndexKind, Payload: payload},
		{ID: "40000000000000000000000000000000", Provider: ir.PostgreSQL, Version: 1, Owner: ir.ObjectID(modelID), Kind: fulltextcontract.IndexKind, Payload: payload},
	}}
	contract := ir.ContractIR{FormatVersion: ir.ContractFormatVersion}
	modelFingerprint, _ := ir.ModelFingerprint(model)
	contractFingerprint, _ := ir.ContractFingerprint(contract)
	file, err := Emit(Request{AppPackage: modelcodegen.PackageSpec{ImportPath: "example.test/app", PackageName: "app"}, ModelPackages: []modelcodegen.PackageSpec{{ImportPath: "example.test/app", PackageName: "app"}}, Actor: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Actor"}, GenerationDigest: strings.Repeat("a", 64), GeneratorVersion: "test", TemplateABIVersion: "test", Schema: SchemaInput{Model: model, Contract: contract, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint}})
	if err != nil {
		t.Fatal(err)
	}
	source := string(file.Source)
	for _, fragment := range []string{"func (client CallerMessageClient[P]) TextSearchMailContent(", "where ...golem.Predicate", "func (client CallerMessageClient[P]) TextSearchMailContentSelect(", "projection golem.Projection", "func (client CallerMessageClient[P]) TextSearchMailContentWith(", "options golem.TextSearchOptions", "golemruntime.CallerTextSearch", "golemruntime.CallerTextSearchSelect", "golemruntime.CallerTextSearchWith", "[]golem.FullTextResult", "func (client SystemMessageClient[P]) TextSearchMailContent(", "golemruntime.SystemTextSearch", "golemruntime.SystemTextSearchWith", "func (client CallerTxMessageClient[P]) TextSearchMailContent(", "golemruntime.CallerTxTextSearch", "golemruntime.CallerTxTextSearchWith", "func (client SystemTxMessageClient[P]) TextSearchMailContent(", "golemruntime.SystemTxTextSearch", "golemruntime.SystemTxTextSearchWith"} {
		if !strings.Contains(source, fragment) {
			t.Fatalf("full-text generated surface missing %q:\n%s", fragment, source)
		}
	}
	if strings.Count(source, "TextSearchMailContent(") != 5 {
		t.Fatalf("provider definitions duplicated full-text methods:\n%s", source)
	}
	compileRegistry(t, map[string]string{
		"app/model.go": `package app
import golem "github.com/eleven-am/golem/go/golem"
type Actor struct{}
type Message struct{}
type MessageCreateInput = golem.CreateInput[Message]
type MessageUpdateInput = golem.UpdateInput[Message]
type MessageUpdateManyInput = golem.UpdateManyInput[Message]
var GolemGeneratedMessageDescriptor = golem.GeneratedModelDescriptor[Message](golem.ModelID{}, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
func GolemGeneratedBindings() golem.PackageBindings[Actor] { return golem.GeneratedPackageBindings[Actor](nil, nil) }
func GolemGeneratedDescriptors() golem.PackageDescriptors { return golem.GeneratedPackageDescriptors(GolemGeneratedMessageDescriptor.Metadata()) }
`,
		"app/search_compat_test.go": `package app
import (
  "context"
  golem "github.com/eleven-am/golem/go/golem"
)
func compileTextSearchCompatibility[P any](caller CallerMessageClient[P], system SystemMessageClient[P], callerTx CallerTxMessageClient[P], systemTx SystemTxMessageClient[P], order golem.OrderTerm[Message], projection golem.Projection[Message], predicates []golem.Predicate[Message]) {
  options := golem.TextSearchOptions[Message]{AllTerms: true, Where: predicates, OrderBy: []golem.OrderTerm[Message]{order}, Select: projection}
  _, _ = caller.TextSearchMailContentWith(context.Background(), "query", 10, options)
  _, _ = system.TextSearchMailContentWith(context.Background(), "query", 10, options)
  _, _ = callerTx.TextSearchMailContentWith(context.Background(), "query", 10, options)
  _, _ = systemTx.TextSearchMailContentWith(context.Background(), "query", 10, options)
  _, _ = caller.TextSearchMailContentWith(context.Background(), "query", 10, golem.TextSearchOptions[Message]{})
  _, _ = caller.TextSearchMailContent(context.Background(), "query", 10, predicates...)
  _, _ = system.TextSearchMailContent(context.Background(), "query", 10, predicates...)
  _, _ = callerTx.TextSearchMailContent(context.Background(), "query", 10, predicates...)
  _, _ = systemTx.TextSearchMailContent(context.Background(), "query", 10, predicates...)
  _, _ = caller.TextSearchMailContentSelect(context.Background(), "query", 10, projection, predicates...)
  _, _ = callerTx.TextSearchMailContentSelect(context.Background(), "query", 10, projection, predicates...)
}
`,
	}, "app/"+Filename, file)
}

func TestSemanticVectorAndTextMethodNameCollisionIsRejected(t *testing.T) {
	for _, names := range [][2]string{{"related", "by_vector_related"}, {"by_vector_related", "related"}} {
		err := validateSemanticMethodNames(map[ir.ModelID][]semanticcontract.Index{"model": {{Name: names[0]}, {Name: names[1]}}})
		if err == nil || !strings.Contains(err.Error(), "collide in Go") {
			t.Fatalf("semantic method collision %v was accepted: %v", names, err)
		}
	}
}

func TestFullTextSelectMethodNameCollisionIsRejected(t *testing.T) {
	for _, colliding := range []string{"mail_content_select", "mail_content_with"} {
		err := validateFullTextMethodNames(map[ir.ModelID][]fulltextcontract.Index{
			"model": {{Name: "mail_content"}, {Name: colliding}},
		})
		if err == nil || !strings.Contains(err.Error(), "collide in Go") {
			t.Fatalf("method collision %q error=%v", colliding, err)
		}
	}
}

func TestEmitCompilesWhenActorModelsAndAppSharePackage(t *testing.T) {
	spec := modelcodegen.PackageSpec{ImportPath: "example.test/app", PackageName: "app"}
	file, err := Emit(completeRequest(t, Request{AppPackage: spec, ModelPackages: []modelcodegen.PackageSpec{spec}, Actor: ir.GoNamedTypeIR{PackagePath: spec.ImportPath, Name: "Actor"}, GenerationDigest: strings.Repeat("a", 64)}))
	if err != nil {
		t.Fatal(err)
	}
	source := string(file.Source)
	if strings.Contains(source, `example.test/app`) || !strings.Contains(source, "ApplicationBindings[Actor]") || !strings.Contains(source, "GolemGeneratedBindings()") {
		t.Fatalf("same-package registry used a self import or lost local identities:\n%s", source)
	}
	compileRegistry(t, map[string]string{
		"app/app.go": `package app
import golem "github.com/eleven-am/golem/go/golem"
type Actor struct{}
func GolemGeneratedBindings() golem.PackageBindings[Actor] {
	return golem.GeneratedPackageBindings[Actor](nil, nil)
}
func GolemGeneratedDescriptors() golem.PackageDescriptors { return golem.GeneratedPackageDescriptors() }
`,
		"app/registry_test.go": `package app
import (
 "testing"
 golem "github.com/eleven-am/golem/go/golem"
)
func TestGeneratedSchemaBundleRetainsOneInstance(t *testing.T) {
 if !golem.RuntimeSameSchemaBundle(GolemGeneratedSchemaBundle(), GolemGeneratedSchemaBundle()) {
  t.Fatal("generated bundle is not retained")
 }
}
func TestFinalRegistryRejectsUnstampedBootstrapPackages(t *testing.T) {
	if _, err := GolemGeneratedApplicationBindings(); err == nil { t.Fatal("unstamped bindings accepted") }
	if _, err := GolemGeneratedApplicationDescriptors(); err == nil { t.Fatal("unstamped descriptors accepted") }
}
`,
	}, "app/"+Filename, file)
}

func TestEmitCompilesWithSeparateActorAndMultipleModelPackages(t *testing.T) {
	file, err := Emit(completeRequest(t, Request{
		AppPackage: modelcodegen.PackageSpec{ImportPath: "example.test/app/generated", PackageName: "generated"},
		ModelPackages: []modelcodegen.PackageSpec{
			{ImportPath: "example.test/app/modelb", PackageName: "modelb"},
			{ImportPath: "example.test/app/modela", PackageName: "modela"},
		},
		Actor: ir.GoNamedTypeIR{PackagePath: "example.test/app/security", Name: "Actor"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	compileRegistry(t, map[string]string{
		"security/actor.go": "package security\ntype Actor struct{}\n",
		"modela/model.go":   packageBindingsSource("modela"),
		"modelb/model.go":   packageBindingsSource("modelb"),
		"generated/doc.go":  "package generated\n",
	}, "generated/"+Filename, file)
}

func TestSchemaBundleEmbedsExactCanonicalDocumentsInProviderOrderAndRejectsMismatches(t *testing.T) {
	model := ir.ModelIR{FormatVersion: ir.ModelFormatVersion, Providers: []ir.Provider{ir.PostgreSQL, ir.SQLite}}
	contract := ir.ContractIR{FormatVersion: ir.ContractFormatVersion}
	modelFingerprint, _ := ir.ModelFingerprint(model)
	contractFingerprint, _ := ir.ContractFingerprint(contract)
	sqlite := normalizedProviderSchema(t, physical.SQLiteManifest(), "main")
	postgres := normalizedProviderSchema(t, physical.PostgreSQLManifest(), "public")
	sqliteFingerprint, _ := physical.PhysicalFingerprint(sqlite)
	postgresFingerprint, _ := physical.PhysicalFingerprint(postgres)
	sqliteSystemFingerprint, _ := physical.SystemFingerprint(sqlite.Provider, sqlite.System)
	postgresSystemFingerprint, _ := physical.SystemFingerprint(postgres.Provider, postgres.System)
	request := Request{
		AppPackage:       modelcodegen.PackageSpec{ImportPath: "example.test/app", PackageName: "app"},
		Actor:            ir.GoNamedTypeIR{PackagePath: "example.test/security", Name: "Actor"},
		GenerationDigest: strings.Repeat("a", 64), GeneratorVersion: "test-generator", TemplateABIVersion: "test-template",
		Schema: SchemaInput{Model: model, Contract: contract, ModelFingerprint: modelFingerprint, ContractFingerprint: contractFingerprint, Providers: []ProviderInput{
			{Schema: postgres, Fingerprint: ir.Fingerprint(postgresFingerprint.String()), SystemFingerprint: ir.Fingerprint(postgresSystemFingerprint.String())},
			{Schema: sqlite, Fingerprint: ir.Fingerprint(sqliteFingerprint.String()), SystemFingerprint: ir.Fingerprint(sqliteSystemFingerprint.String())},
		}},
	}
	prepared, err := prepareSchemaBundle(request)
	if err != nil {
		t.Fatal(err)
	}
	wantModel, _ := ir.CanonicalModel(model)
	wantContract, _ := ir.CanonicalContract(contract)
	wantSQLite, _ := physical.CanonicalEncode(sqlite)
	wantPostgres, _ := physical.CanonicalEncode(postgres)
	if !bytes.Equal(prepared.model.payload, wantModel) || !bytes.Equal(prepared.contract.payload, wantContract) {
		t.Fatal("logical bundle documents differ from canonical IR encodings")
	}
	if len(prepared.providers) != 2 || prepared.providers[0].provider != ir.PostgreSQL || prepared.providers[1].provider != ir.SQLite {
		t.Fatalf("provider order=%v", []ir.Provider{prepared.providers[0].provider, prepared.providers[1].provider})
	}
	// Provider identity order is lexical and therefore PostgreSQL precedes
	// SQLite, regardless of request order.
	if !bytes.Equal(prepared.providers[0].document.payload, wantPostgres) || !bytes.Equal(prepared.providers[1].document.payload, wantSQLite) {
		t.Fatal("physical bundle documents differ from canonical PhysicalSchema encodings")
	}
	file, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	source := string(file.Source)
	documents := []preparedDocument{prepared.model, prepared.contract, prepared.providers[0].document, prepared.providers[1].document}
	if len(file.Data) != len(documents) {
		t.Fatalf("registry data files = %d, want %d", len(file.Data), len(documents))
	}
	for index, document := range documents {
		data := file.Data[index]
		variable := fmt.Sprintf("golemGeneratedSchemaData%d", index)
		if !bytes.Equal(data.Content, document.payload) ||
			!strings.Contains(source, "//go:embed "+filepath.Base(data.Path)+"\nvar "+variable+" []byte") ||
			!strings.Contains(source, documentLiteral("golem", document, variable)) {
			t.Fatalf("registry file %s did not embed the canonical bytes with the original digest", data.Path)
		}
	}
	for _, provider := range prepared.providers {
		if !strings.Contains(source, digestLiteral("golem", provider.systemFingerprint)) {
			t.Fatal("generated registry does not bind the system schema fingerprint")
		}
	}
	if strings.Index(source, "golem.PostgreSQL") > strings.Index(source, "golem.SQLite") {
		t.Fatal("generated provider bundle order is not deterministic")
	}

	t.Run("model", func(t *testing.T) {
		tampered := request
		tampered.Schema.Model.Schema.StableName = "tampered"
		if _, err := Emit(tampered); err == nil || !strings.Contains(err.Error(), "model blob/fingerprint mismatch") {
			t.Fatalf("error=%v", err)
		}
	})
	t.Run("contract", func(t *testing.T) {
		tampered := request
		tampered.Schema.Contract.Methods = []ir.AttachedMethodIR{{Name: "Tampered"}}
		if _, err := Emit(tampered); err == nil || !strings.Contains(err.Error(), "contract blob/fingerprint mismatch") {
			t.Fatalf("error=%v", err)
		}
	})
	t.Run("physical", func(t *testing.T) {
		tampered := request
		tampered.Schema.Providers = append([]ProviderInput(nil), request.Schema.Providers...)
		tampered.Schema.Providers[0].Schema.Namespace.Name = "changed"
		if _, err := Emit(tampered); err == nil || !strings.Contains(err.Error(), "blob/fingerprint mismatch") {
			t.Fatalf("error=%v", err)
		}
	})
	t.Run("system", func(t *testing.T) {
		tampered := request
		tampered.Schema.Providers = append([]ProviderInput(nil), request.Schema.Providers...)
		tampered.Schema.Providers[0].Schema.System.Objects = append([]physical.SystemObject(nil), request.Schema.Providers[0].Schema.System.Objects...)
		tampered.Schema.Providers[0].Schema.System.Objects[0].Name = "_golem_migrations_changed"
		before, _ := physical.PhysicalFingerprint(request.Schema.Providers[0].Schema)
		after, _ := physical.PhysicalFingerprint(tampered.Schema.Providers[0].Schema)
		if before != after {
			t.Fatal("test mutation unexpectedly changed the application physical fingerprint")
		}
		if _, err := Emit(tampered); err == nil || !strings.Contains(err.Error(), "system blob/fingerprint mismatch") {
			t.Fatalf("error=%v", err)
		}
	})
}

func completeRequest(t *testing.T, request Request) Request {
	t.Helper()
	model := ir.ModelIR{FormatVersion: ir.ModelFormatVersion}
	contract := ir.ContractIR{FormatVersion: ir.ContractFormatVersion}
	request.Schema.Model = model
	request.Schema.Contract = contract
	request.Schema.ModelFingerprint, _ = ir.ModelFingerprint(model)
	request.Schema.ContractFingerprint, _ = ir.ContractFingerprint(contract)
	if request.GenerationDigest == "" {
		request.GenerationDigest = strings.Repeat("0", 64)
	}
	if request.GeneratorVersion == "" {
		request.GeneratorVersion = "test-generator"
	}
	if request.TemplateABIVersion == "" {
		request.TemplateABIVersion = "test-template"
	}
	return request
}

func normalizedProviderSchema(t *testing.T, provider physical.ProviderManifest, namespace physical.PhysicalName) physical.PhysicalSchema {
	t.Helper()
	systemNamespace := physical.PhysicalName("_golem")
	if provider.Provider == ir.SQLite {
		systemNamespace = "main"
	}
	schema, err := physical.Normalize(physical.PhysicalSchema{
		Version: physical.SchemaFormatVersion, CanonicalVersion: physical.CanonicalFormatVersion,
		Provider: provider, Namespace: physical.Namespace{Name: namespace},
		System: physical.SystemSchema{Version: 1, Namespace: physical.Namespace{Name: systemNamespace}, Objects: []physical.SystemObject{
			{ID: physical.MigrationLedgerObjectIDV1, Kind: physical.SystemMigrationLedger, Version: 1, Name: "_golem_migrations"},
			{ID: physical.MigrationLockObjectIDV1, Kind: physical.SystemMigrationLock, Version: 1, Name: "_golem_migration_lock"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func packageBindingsSource(packageName string) string {
	return fmt.Sprintf(`package %s
import (
	golem "github.com/eleven-am/golem/go/golem"
	"example.test/app/security"
)
func GolemGeneratedBindings() golem.PackageBindings[security.Actor] {
	return golem.GeneratedPackageBindings[security.Actor](nil, nil)
}
func GolemGeneratedDescriptors() golem.PackageDescriptors { return golem.GeneratedPackageDescriptors() }
`, packageName)
}

func compileRegistry(t *testing.T, handwritten map[string]string, generatedPath string, generated File) {
	t.Helper()
	root := t.TempDir()
	module := fmt.Sprintf("module example.test/app\n\ngo 1.26\n\nrequire github.com/eleven-am/golem/go v0.0.0\n\nreplace github.com/eleven-am/golem/go => %s\n", moduleDir(t))
	writeRegistryTestFile(t, filepath.Join(root, "go.mod"), module)
	for path, source := range handwritten {
		writeRegistryTestFile(t, filepath.Join(root, path), source)
	}
	writeRegistryTestFile(t, filepath.Join(root, generatedPath), string(generated.Source))
	for _, data := range generated.Data {
		writeRegistryTestFile(t, filepath.Join(root, filepath.Dir(generatedPath), filepath.Base(data.Path)), string(data.Content))
	}
	command := exec.Command("go", "test", "-mod=mod", "./...")
	command.Dir = root
	command.Env = append(os.Environ(), "GOWORK=off")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generated application registry does not compile: %v\n%s", err, output)
	}
}

func writeRegistryTestFile(t *testing.T, path, source string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}

func moduleDir(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../../../.."))
}
