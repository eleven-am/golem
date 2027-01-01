// Package runtime is the public application-runtime boundary used by generated
// Golem application packages. It owns immutable schema/provider state and
// resolves the actor for every caller execution.
package runtime

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
	fulltextruntime "github.com/eleven-am/golem/go/internal/fulltext/runtime"
	"github.com/eleven-am/golem/go/internal/migration"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/policy/evaluate"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	policyoperator "github.com/eleven-am/golem/go/internal/policy/operator"
	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	queueworker "github.com/eleven-am/golem/go/internal/queue/worker"
	readbind "github.com/eleven-am/golem/go/internal/read/bind"
	readdecode "github.com/eleven-am/golem/go/internal/read/decode"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
	readplan "github.com/eleven-am/golem/go/internal/read/plan"
	readsql "github.com/eleven-am/golem/go/internal/read/sql"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	"github.com/eleven-am/golem/go/internal/subscription"
	"github.com/eleven-am/golem/go/observe"
	providerapi "github.com/eleven-am/golem/go/provider"
	"github.com/eleven-am/golem/go/queue"
	"github.com/jmoiron/sqlx"
)

// Config contains application infrastructure and generated artifacts. P is the
// application's authenticated principal type; A is the actor type consumed by
// model policy methods.
//
// Applications normally do not build a Config directly. The generated package's
// Open takes a generated Config[P] and forwards its fields here, filling
// ExtensionBindings, Bundle, Bindings, Descriptors, EventRegistry and
// EventFactories from generated code. Open validates the whole value and
// returns an error instead of an App when any field is missing or inconsistent.
type Config[P, A any] struct {
	// ExtensionBindings binds the extension methods the schema declares on
	// receiver types to the application's receiver values. Generated Open fills
	// it from the generated Config's Extensions field. Open refuses with
	// P5_EXTENSION_BINDING when it does not cover the declared receivers.
	ExtensionBindings golem.RuntimeExtensionBindings
	// Database is the verified database handle the application runs on. It is
	// required. Its connection pool must be idle while Open runs, and Open
	// restores the pool settings the handle was opened with before checking
	// schema, migrations and provider capabilities.
	Database *providerapi.Database
	// Embeddings maps each embedding space named by a semantic index to its
	// provider. Every space used by the schema must be present with the
	// generated dimensions, or Open fails with P9_SEMANTIC_CONFIG. The zero
	// value is an empty registry, which is valid when the schema declares no
	// semantic index.
	Embeddings embedding.Registry
	// Bundle is the generated schema bundle. Generated Open fills it.
	Bundle golem.SchemaBundle
	// Bindings holds the generated policy, hook and operation bindings for
	// actor type A. Generated Open fills it. It must come from the same
	// generation as Bundle and Descriptors, or Open fails with
	// P3_RUNTIME_GENERATION.
	Bindings golem.ApplicationBindings[A]
	// Descriptors holds the generated model descriptors. Generated Open fills
	// it. It must come from the same generation as Bundle and Bindings.
	Descriptors golem.ApplicationDescriptors
	// ReadLimits bounds each read. The zero value selects the defaults described
	// on ReadLimits.
	ReadLimits ReadLimits
	// MutationLimits bounds each mutation transaction. The zero value selects
	// the defaults described on MutationLimits.
	MutationLimits MutationLimits
	// AnalyticsLimits bounds aggregate, group and scoped queries. The zero value
	// selects the defaults described on AnalyticsLimits.
	AnalyticsLimits AnalyticsLimits
	// EventRegistry describes the generated event models. Generated Open fills
	// it. It must be empty when no model enables Subscriptions and must match
	// the subscription-enabled models otherwise.
	EventRegistry golem.EventRegistry
	// EventFactories builds typed events for the subscription-enabled models.
	// Generated Open fills it under the same rules as EventRegistry.
	EventFactories EventFactoryRegistry
	// EventLimits bounds the event publisher, subscriptions and encoded event
	// sizes. Zero fields select the defaults of the events package. A positive
	// MaxSubscriptionsPerPrincipal requires SubscriptionPrincipalKey.
	EventLimits events.Limits
	// EventTransport delivers published events to subscribers. It is required
	// when any model enables Subscriptions, and it must report itself
	// available. A cross-process transport additionally requires PostgreSQL,
	// runtime binding and a payload limit no lower than
	// EventLimits.MaxEncodedEventBytes. Open fails with GOLEM_EVENT_CONFIG
	// otherwise.
	EventTransport events.EventTransport
	// EventDependencyEvidence enables the dependency evidence writer: create and
	// update facts also carry committed relation keys, so streams that depend
	// on related models can rule out unrelated changes instead of resyncing.
	// The writer produces outbox facts that older readers cannot decode, so
	// every publisher, subscriber and restore reader sharing the database must
	// be updated first. golem.EventReadAfterReady requires it together with a
	// process-local transport. The default is off. The generated Config exposes
	// this field only when a model enables Subscriptions.
	EventDependencyEvidence bool
	// Observer receives runtime observations for opening, reads, mutations,
	// queue work, events and migrations. Nil disables observation.
	Observer observe.Observer
	// CDCAdapters feed changes made outside Golem into the event outbox. They
	// require a subscription-enabled model, are refused when the schema needs
	// historical policy evidence that an adapter cannot supply, and run only
	// while RunEventPublisher runs.
	CDCAdapters []events.CDCAdapter
	// ReportEventOperator receives one audit record for each event operator
	// decision, such as resume, retire and retention. It is required when any
	// model enables Subscriptions. A panic in it does not change the decision.
	ReportEventOperator events.OperatorAudit
	// HistoricalEventBundles supplies the schema bundles of older producer
	// generations whose outbox facts may still need decoding. Nil means only
	// the active generation is decoded.
	HistoricalEventBundles []golem.SchemaBundle
	// AfterCommitError receives failures of after-commit hooks. The committed
	// mutation still succeeds. It is required when any after-commit hook is
	// bound, or Open fails with P4_RUNTIME_CONFIG.
	AfterCommitError func(context.Context, golem.AfterCommitFailure)
	// AuditPrincipal returns the identity recorded for a principal in scoped
	// query audit records. ForPrincipal calls it once per Caller. It is required
	// when the schema enables scoped reads.
	AuditPrincipal func(P) string
	// ReportScopedQuery receives one audit record for each scoped query,
	// including refused ones. A panic in it is recovered. It is required when
	// the schema enables scoped reads.
	ReportScopedQuery func(context.Context, golem.ScopedAuditRecord)
	// ResolvePrincipal maps an authenticated principal to the actor that model
	// policies receive. It is required. ForPrincipal and AuthenticatePrincipal
	// call it on every call; an error is returned as CodeUnauthenticated and is
	// never treated as system access.
	ResolvePrincipal func(context.Context, P) (A, error)
	// SnapshotPrincipal returns an owned copy of a principal that event streams
	// and invalidation subscriptions keep to resolve the principal again later.
	// When nil, the principal must be deeply immutable, or opening such a
	// stream fails with CodeSubscriptionRevalidation.
	SnapshotPrincipal func(P) (P, error)
	// SnapshotActor transfers ownership of mutable actor shapes into one stable
	// caller snapshot shared by policy construction and hooks. When omitted,
	// ForPrincipal accepts only deeply immutable value actors.
	SnapshotActor func(A) (A, error)
	// Queue enables the durable job queue. When omitted, no job storage is
	// created and every queue entry point refuses with CodeConfigInvalid. It is
	// required when the schema declares a semantic index.
	//
	// Open clones Queue.Registry, so every job type must be registered before
	// Open; later registrations are not seen. A handler that needs the
	// application registers before Open with a closure over the application
	// variable, which is assigned from Open's result and read only when the
	// handler runs, for example by calling its System method.
	Queue *QueueConfig
	// QueueFailed lists failure callbacks built with OnJobFailed. Each must name
	// a job type registered in Queue.Registry, at most one per type, and the
	// list requires Queue. Open refuses violations with CodeConfigInvalid.
	QueueFailed []JobFailed[P, A]
	// PolicyCache configures the per-actor policy set cache. The zero value
	// enables it with the defaults described on PolicyCacheConfig.
	PolicyCache PolicyCacheConfig
	// PolicyCacheKey returns the cache key for an actor, or false to build that
	// actor's policy set without caching. Actors with equal keys share one
	// policy set, so the key must capture everything the policies read. When
	// nil and SnapshotActor is nil, an actor made only of booleans, numbers,
	// strings, and structs, arrays and interfaces of them is keyed by value; any
	// other actor, or any actor when SnapshotActor is set, is not cached.
	PolicyCacheKey func(A) (string, bool)
	// SubscriptionPrincipalKey groups principals for
	// EventLimits.MaxSubscriptionsPerPrincipal. Returning false exempts that
	// principal from the limit. It is required when that limit is positive.
	SubscriptionPrincipalKey func(P) (string, bool)
	// Pages supplies continuation keys and scope for registered page queries.
	// It is required when the schema registers a PageQuery and refused when it
	// registers none; Open fails with P6_PAGE_CONFIG in either case. The
	// generated Config exposes it only when a page query exists.
	Pages *PageConfig[A]
}

// App is one opened application runtime, returned by Open. It owns the schema,
// providers, policy cache, event runtime and job queue for one database and is
// safe for concurrent use. Open starts no background work; run RunQueueWorker
// and RunEventPublisher to process jobs and publish events.
type App[P, A any] struct {
	eventDependencyEvidence   bool
	dependencyWriter          [16]byte
	extensionBindings         golem.RuntimeExtensionBindings
	dataIncarnation           golem.DataIncarnation
	databaseHandle            *providerapi.Database
	backend                   providerhandle.Operations
	writerAdmission           providerhandle.MutationWriterAdmission
	database                  *sqlx.DB
	provider                  policyir.Provider
	registry                  *schema.Registry
	providers                 policyir.ProviderSet
	capabilities              policysql.CapabilityProof
	bindings                  golem.ApplicationBindings[A]
	descriptors               golem.ApplicationDescriptors
	resolvePrincipal          func(context.Context, P) (A, error)
	snapshotActor             func(A) (A, error)
	policyCache               *policyCache
	policyCacheKey            func(A) (string, bool)
	readLimits                normalizedReadLimits
	mutationLimits            normalizedMutationLimits
	analyticsLimits           normalizedAnalyticsLimits
	eventRegistry             golem.EventRegistry
	eventFactories            EventFactoryRegistry
	eventLimits               events.Limits
	eventTransport            events.EventTransport
	eventObserver             events.Observer
	observer                  observe.Observer
	eventSchemas              *eventSchemaHistory
	eventProvider             golem.Provider
	eventPublisher            eventPublisherRunner
	eventOperator             events.Operator
	eventAdapters             []events.CDCAdapter
	eventCDCWorkers           []eventCDCWorker
	eventAdapterNames         []string
	eventModels               []golem.ModelID
	eventTransportABI         events.TransportCapabilities
	eventRunning              atomic.Bool
	eventDelivery             eventprovider.Coordinator
	eventTopologyReported     atomic.Bool
	snapshotPrincipal         func(P) (P, error)
	eventMu                   sync.Mutex
	eventHubs                 map[golem.ModelID]*subscription.ModelHub[any]
	nextSubscription          atomic.Uint64
	subscriptionPrincipalKey  func(P) (string, bool)
	subscriptionCounts        subscriptionCounter
	deleteCoverageReported    sync.Map
	afterCommitError          func(context.Context, golem.AfterCommitFailure)
	auditPrincipal            func(P) string
	reportScopedQuery         func(context.Context, golem.ScopedAuditRecord)
	nextExecution             atomic.Uint64
	semantic                  *semanticruntime.Manager
	fulltext                  *fulltextruntime.Manager
	semanticDrain             queue.Type[semanticJob]
	semanticReconcile         queue.Type[semanticJob]
	semanticReconcileInterval time.Duration
	queueStore                queueprovider.Store
	reviewedUnmanaged         []physical.UnmanagedObject
	queueWorker               *queueworker.Worker
	queueOperator             queue.Operator
	queueLimits               queue.Limits
	queueRunning              atomic.Bool
	pages                     *pageRuntime[A]
	invalidations             *invalidationRuntime
}

// Caller is one principal-bound execution. Its identity is not shared with
// another Caller; callers whose actors share a policy cache key share one
// immutable policy set.
type Caller[P, A any] struct {
	app       *App[P, A]
	policies  *policyruntime.Set
	actor     A
	execution uint64
	executor  *executionBinding
	auditID   string
	principal P
}

// System is an explicit unrestricted capability. It never resolves a
// principal, builds caller policy, or invokes caller hooks.
type System[P, A any] struct {
	app      *App[P, A]
	executor *executionBinding
}

// PreparedRead is an opaque, schema-bound request. Later P3 planning and
// execution stages consume the private IR without reopening public identities.
type PreparedRead struct {
	request  readir.Request
	policies *policyruntime.Set
	system   bool
	executor *executionBinding
}

// ModelID returns the model the prepared read targets.
func (prepared PreparedRead) ModelID() golem.ModelID {
	return golem.ModelID(prepared.request.ModelID())
}

// Operation returns the read operation the prepared read performs.
func (prepared PreparedRead) Operation() golem.ReadOperation {
	return externalOperation(prepared.request.Operation())
}

// IsSystem reports whether the read was prepared by a System capability and so
// carries no caller policy.
func (prepared PreparedRead) IsSystem() bool { return prepared.system }

// Open validates the complete generated artifact graph, fingerprints, provider
// selection, and live provider capabilities before publishing an App. ctx and
// config.Database are required, and the database pool must be idle. Open
// refuses a schema, migration ledger or managed tables that do not match the
// generated bundle. When Queue is set it creates the job storage if absent, and
// when the schema declares semantic indexes it may enqueue index jobs. It
// starts no background work.
func Open[P, A any](ctx context.Context, config Config[P, A]) (result *App[P, A], resultErr error) {
	if ctx == nil {
		return nil, fmt.Errorf("P3_RUNTIME_CONFIG: context and database are required")
	}
	databaseHandle := config.Database
	if databaseHandle == nil {
		return nil, fmt.Errorf("P3_RUNTIME_CONFIG: context and database are required")
	}
	database := databaseHandle.UnsafeSQLX()
	if database == nil {
		return nil, fmt.Errorf("P3_RUNTIME_CONFIG: database handle is zero or closed")
	}
	backend := (*providerhandle.Database)(databaseHandle).Backend()
	if backend == nil {
		return nil, fmt.Errorf("P3_RUNTIME_PROVIDER: database handle has no provider operations")
	}
	writerAdmission, _ := backend.(providerhandle.MutationWriterAdmission)
	if databaseHandle.Provider() == golem.SQLite && writerAdmission == nil && !(*providerhandle.Database)(databaseHandle).IsUnverifiedForTest() {
		return nil, fmt.Errorf("P3_RUNTIME_PROVIDER: verified SQLite session requires writer admission")
	}
	pool := databaseHandle.Pool()
	if pool.MaximumOpen() < 1 || pool.MaximumIdle() < 1 || pool.MaximumIdle() > pool.MaximumOpen() {
		return nil, fmt.Errorf("P8_RUNTIME_DATABASE: verified database pool configuration is invalid")
	}
	// UnsafeSQLX callers may have changed these knobs since provider.Open.
	// Restore the sealed profile before the runtime capability reproof.
	database.SetMaxOpenConns(pool.MaximumOpen())
	database.SetMaxIdleConns(pool.MaximumIdle())
	database.SetConnMaxLifetime(pool.ConnectionMaximumLifetime())
	database.SetConnMaxIdleTime(pool.ConnectionMaximumIdleTime())
	if database.Stats().MaxOpenConnections != pool.MaximumOpen() {
		return nil, fmt.Errorf("P8_RUNTIME_DATABASE: database pool profile could not be restored")
	}
	if database.Stats().InUse != 0 {
		return nil, fmt.Errorf("P8_RUNTIME_DATABASE: database pool must be idle during application startup")
	}
	providerIdentity := databaseHandle.Provider()
	ctx, openObservation := observeexec.Begin(ctx, config.Observer, providerIdentity, golem.ModelID{}, observe.KindRuntime, observe.OperationRuntimeOpen, observe.PhaseOpen)
	openReason := observe.ReasonInvalidInput
	defer func() {
		if resultErr == nil {
			observeexec.Finish(openObservation, observe.OutcomeSuccess, observe.ReasonNone)
			return
		}
		observeexec.Finish(openObservation, observe.OutcomeRefused, openReason)
	}()
	if databaseHandle.Capabilities().Provider() != providerIdentity {
		openReason = observe.ReasonCapability
		return nil, fmt.Errorf("P3_RUNTIME_PROVIDER: database handle capabilities do not match its provider")
	}
	provider, ok := internalProvider(providerIdentity)
	if !ok {
		openReason = observe.ReasonProvider
		return nil, fmt.Errorf("P3_RUNTIME_PROVIDER: unsupported database provider %q", providerIdentity)
	}
	if config.ResolvePrincipal == nil {
		return nil, fmt.Errorf("P3_RUNTIME_CONFIG: principal resolver is required")
	}
	cache, err := newPolicyCache(config.PolicyCache)
	if err != nil {
		return nil, err
	}
	readLimits, err := normalizeReadLimits(config.ReadLimits)
	if err != nil {
		return nil, fmt.Errorf("P3_RUNTIME_CONFIG: invalid read limits: %w", err)
	}
	mutationLimits, err := normalizeMutationLimits(config.MutationLimits)
	if err != nil {
		return nil, fmt.Errorf("P4_RUNTIME_CONFIG: invalid mutation limits: %w", err)
	}
	analyticsLimits, err := normalizeAnalyticsLimits(config.AnalyticsLimits)
	if err != nil {
		return nil, fmt.Errorf("P6_RUNTIME_CONFIG: invalid analytics limits: %w", err)
	}
	registry, err := schema.New(config.Bundle)
	if err != nil {
		return nil, fmt.Errorf("P3_RUNTIME_SCHEMA: %w", err)
	}
	prepared, err := schema.PrepareActive(config.Bundle)
	if err != nil {
		return nil, err
	}
	if err := golem.RuntimeValidateExtensionBindings(config.ExtensionBindings, prepared.ExtensionReceivers()); err != nil {
		return nil, fmt.Errorf("P5_EXTENSION_BINDING: %w", err)
	}
	pages, err := newPageRuntime(config.Pages, config.Bundle, config.Bindings)
	if err != nil {
		return nil, err
	}
	invalidations, err := newInvalidationRuntime(config.Bundle, config.Bindings)
	if err != nil {
		return nil, err
	}
	if registry.HasScopedReads() && (config.AuditPrincipal == nil || config.ReportScopedQuery == nil) {
		return nil, fmt.Errorf("P6_RUNTIME_CONFIG: AuditPrincipal and ReportScopedQuery are required when scoped reads are enabled")
	}
	eventSchemas, err := newEventSchemaHistory(registry, config.HistoricalEventBundles)
	if err != nil {
		return nil, err
	}
	eventLimits, err := validateEventConfiguration(config, registry, providerIdentity)
	if err != nil {
		return nil, err
	}
	if config.Bindings.GenerationDigest() != registry.GenerationDigest() || config.Descriptors.GenerationDigest() != registry.GenerationDigest() {
		return nil, fmt.Errorf("P3_RUNTIME_GENERATION: bindings, descriptors, and schema differ")
	}
	providers, err := providerSet(registry)
	if err != nil || !providers.Contains(provider) {
		return nil, fmt.Errorf("P3_RUNTIME_PROVIDER: provider is not declared by the active schema")
	}
	if err := validateInventory(config.Bindings, config.Descriptors, registry); err != nil {
		return nil, err
	}
	if err := validateAfterCommitHandler(config.Bindings, config.AfterCommitError); err != nil {
		return nil, err
	}
	expected, err := selectedPhysicalSchema(config.Bundle, providerIdentity)
	if err != nil {
		return nil, fmt.Errorf("P3_RUNTIME_SCHEMA: generated physical schema is invalid")
	}
	semanticInventory, err := semanticruntime.NewInventory(expected, config.Embeddings)
	if err != nil {
		openReason = observe.ReasonCapability
		return nil, err
	}
	fullTextManager, err := fulltextruntime.NewManager(database, expected.Provider.Provider, expected)
	if err != nil {
		openReason = observe.ReasonCapability
		return nil, err
	}
	migrationStartup, err := prepareReviewedMigrationStartup(databaseHandle, config.Bundle, providerIdentity, expected)
	if err != nil {
		openReason = observe.ReasonMigrationHistory
		return nil, err
	}
	migrationContext, migrationObservation := observeexec.BeginChild(ctx, golem.ModelID{}, observe.KindMigration, observe.OperationMigrationInspect, observe.PhaseVerify)
	if err := verifyReviewedMigrationLedger(migrationContext, database, backend, expected.System, migrationStartup); err != nil {
		outcome, reason := migrationCheckObservation(err)
		observeexec.Finish(migrationObservation, outcome, reason)
		openReason = reason
		return nil, err
	}
	observeexec.Finish(migrationObservation, observe.OutcomeSuccess, observe.ReasonNone)
	var semanticManager *semanticruntime.Manager
	if migrationStartup != nil && len(migrationStartup.manifest.Entries) != 0 {
		entries := migrationStartup.manifest.Entries
		var acquireWriter func(context.Context) (func(), error)
		if writerAdmission != nil {
			acquireWriter = writerAdmission.AcquireMutationWriter
		}
		semanticManager, err = semanticruntime.NewReviewedManager(database, expected, semanticInventory, string(entries[len(entries)-1].ChainHash), acquireWriter, config.Observer)
	} else {
		semanticManager, err = semanticruntime.NewManager(database, expected.Provider.Provider, expected, semanticInventory, config.Observer)
	}
	if err != nil {
		openReason = observe.ReasonCapability
		return nil, err
	}
	openReason = observe.ReasonCapability
	proof, err := proveCapabilities(ctx, database, backend, [32]byte(registry.ModelFingerprint()), pool.MaximumOpen())
	if err != nil {
		return nil, fmt.Errorf("P3_RUNTIME_CAPABILITY: database capabilities are incompatible")
	}
	if err := verifyPhysical(ctx, database, backend, expected); err != nil {
		openReason = observe.ReasonSchemaDrift
		return nil, fmt.Errorf("P3_RUNTIME_DRIFT: managed database schema is incompatible")
	}
	incarnation, err := loadDataIncarnation(ctx, database, backend, expected.System, config.Bundle)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("P12_RUNTIME_INCARNATION: durable data identity is unavailable")
	}
	if pages != nil {
		if !incarnation.Valid() {
			return nil, fmt.Errorf("P6_PAGE_CONFIG: PageQuery requires admitted durable data identity")
		}
		pages.incarnation = incarnation.String()
	}
	app := &App[P, A]{extensionBindings: config.ExtensionBindings, backend: backend, writerAdmission: writerAdmission, databaseHandle: databaseHandle, database: database, provider: provider, registry: registry, providers: providers, capabilities: proof, bindings: config.Bindings, descriptors: config.Descriptors, resolvePrincipal: config.ResolvePrincipal, snapshotActor: config.SnapshotActor, policyCache: cache, policyCacheKey: config.PolicyCacheKey, readLimits: readLimits, mutationLimits: mutationLimits, analyticsLimits: analyticsLimits, eventRegistry: config.EventRegistry, eventFactories: config.EventFactories, eventLimits: eventLimits, eventTransport: config.EventTransport, observer: config.Observer, eventSchemas: eventSchemas, eventProvider: providerIdentity, snapshotPrincipal: config.SnapshotPrincipal, subscriptionPrincipalKey: config.SubscriptionPrincipalKey, eventHubs: make(map[golem.ModelID]*subscription.ModelHub[any]), afterCommitError: config.AfterCommitError, auditPrincipal: config.AuditPrincipal, reportScopedQuery: config.ReportScopedQuery, semantic: semanticManager, fulltext: fullTextManager, reviewedUnmanaged: expected.Unmanaged}
	app.eventObserver = adaptEventObserver(config.Observer, providerIdentity)
	app.eventDependencyEvidence = config.EventDependencyEvidence
	if app.eventDependencyEvidence && mutationHistoryWriterVersion != mutationfact.FormatVersion {
		return nil, events.Failf(events.CodeEventConfig, "dependency evidence requires the ordinary fact writer")
	}
	if app.eventDependencyEvidence && events.CapabilitiesOf(app.eventTransport).Scope() == events.TransportScopeProcessLocal {
		writer, err := newMutationEventID()
		if err != nil {
			return nil, err
		}
		app.dependencyWriter = [16]byte(writer)
	}
	app.dataIncarnation = incarnation
	app.pages = pages
	app.invalidations = invalidations
	providerhandle.AttachMaintenanceObserver((*providerhandle.Database)(databaseHandle), config.Observer)
	if err := app.initializeEventRuntime(config.CDCAdapters, config.ReportEventOperator); err != nil {
		return nil, err
	}
	if err := app.initializeQueueRuntime(ctx, config.Queue, config.QueueFailed); err != nil {
		return nil, err
	}
	if err := app.startSemanticJobs(ctx); err != nil {
		openReason = observe.ReasonCapability
		return nil, err
	}
	return app, nil
}

// RefreshSemanticIndexes reconciles every declared semantic index with its
// current source rows. Unchanged rows do not call the embedding provider.
// Reconciliation reads the whole owner table, which is what lets it observe
// writes Golem never saw: the raw handle, an attached backfill, another
// service.
func (app *App[P, A]) RefreshSemanticIndexes(ctx context.Context) error {
	if app == nil || app.semantic == nil || ctx == nil {
		return fmt.Errorf("P9_SEMANTIC_RUNTIME: application and context are required")
	}
	if err := providerhandle.RefuseMutationWriterReentry(ctx, app.database); err != nil {
		return err
	}
	return app.semantic.RefreshAll(ctx)
}

// RefreshSemanticIndex reconciles one declared semantic index. Writes made
// through Golem need no call here; they mark their own records and a drain job
// carries them.
func (app *App[P, A]) RefreshSemanticIndex(ctx context.Context, model golem.ModelID, name string) error {
	if app == nil || app.semantic == nil || ctx == nil {
		return fmt.Errorf("P9_SEMANTIC_RUNTIME: application and context are required")
	}
	if err := providerhandle.RefuseMutationWriterReentry(ctx, app.database); err != nil {
		return err
	}
	return app.semantic.Refresh(ctx, semanticIndexModel(model), name)
}

func validateEventConfiguration[P, A any](config Config[P, A], registry *schema.Registry, providerIdentity golem.Provider) (events.Limits, error) {
	limits, err := events.NormalizeLimits(config.EventLimits)
	if err != nil {
		return events.Limits{}, err
	}
	if limits.MaxSubscriptionsPerPrincipal > 0 && config.SubscriptionPrincipalKey == nil {
		return events.Limits{}, events.Failf(events.CodeEventConfig, "MaxSubscriptionsPerPrincipal (%d) requires SubscriptionPrincipalKey", limits.MaxSubscriptionsPerPrincipal)
	}
	if config.EventTransport != nil {
		capabilities, topologyErr := validateEventTransportTopology(providerIdentity, config.EventTransport)
		if topologyErr != nil {
			return events.Limits{}, topologyErr
		}
		if err := validateEventTransportPayloadLimit(capabilities, config.EventTransport, limits.MaxEncodedEventBytes); err != nil {
			return events.Limits{}, err
		}
	}
	subscribed := make(map[golem.ModelID]bool)
	for _, descriptor := range config.Descriptors.Models() {
		model, ok := registry.Model(descriptor.ModelID())
		if ok && model.SubscriptionsEnabled() {
			subscribed[descriptor.ModelID()] = true
		}
	}
	generated := config.EventRegistry.Models()
	if len(subscribed) == 0 {
		if len(generated) != 0 {
			return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event registry exists without subscription-enabled models")
		}
		if len(config.CDCAdapters) != 0 {
			return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: CDC adapters require subscription-enabled models")
		}
		return limits, nil
	}
	if config.EventRegistry.GenerationDigest() != registry.GenerationDigest() || len(generated) != len(subscribed) {
		return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event registry and active schema differ")
	}
	if config.EventFactories.GenerationDigest() != registry.GenerationDigest() || len(config.EventFactories.modelIDs()) != len(subscribed) {
		return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event factories and active schema differ")
	}
	for _, metadata := range generated {
		model, ok := registry.Model(metadata.ModelID())
		fingerprint, _, eventOK := model.EventSchema()
		digest := metadata.EventSchemaDigest()
		if !ok || !subscribed[metadata.ModelID()] || !eventOK || string(fingerprint) != hex.EncodeToString(digest[:]) {
			return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: generated event model and active schema differ")
		}
		factory := config.EventFactories.factories[metadata.ModelID()]
		if factory == nil || factory.EventSchemaDigest() != metadata.EventSchemaDigest() {
			return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: generated event factory and schema differ")
		}
	}
	if config.EventTransport == nil {
		return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event transport is required for subscription-enabled models")
	}
	if config.ReportEventOperator == nil {
		return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: ReportEventOperator is required for subscription-enabled models")
	}
	if !events.AvailabilityOf(config.EventTransport) {
		return events.Limits{}, fmt.Errorf("GOLEM_EVENT_CONFIG: required event transport is unavailable")
	}
	if _, err := events.ValidateCDCAdapters(providerIdentity, config.CDCAdapters); err != nil {
		return events.Limits{}, err
	}
	if len(config.CDCAdapters) != 0 && mutationHistoryWriterRequired(registry) {
		// Current adapters carry changed row images, not a complete graph from
		// the external source transaction. A later recorder transaction cannot
		// establish those historical relationships or certify their snapshot.
		return events.Limits{}, events.Failf(events.CodeEventConfig, "CDCAdapters cannot supply the source-transaction historical policy evidence required by this writer")
	}
	return limits, nil
}

func validateEventTransportPayloadLimit(capabilities events.TransportCapabilities, transport events.EventTransport, required int) error {
	if capabilities.Scope() != events.TransportScopeCrossProcess {
		return nil
	}
	limit, ok := events.PayloadLimitOf(transport)
	if !ok {
		return fmt.Errorf("GOLEM_EVENT_CONFIG: cross-process event transport must report a positive encoded payload limit")
	}
	if limit < required {
		return fmt.Errorf("GOLEM_EVENT_CONFIG: cross-process event transport payload limit is below MaxEncodedEventBytes")
	}
	return nil
}

func validateEventTransportTopology(providerIdentity golem.Provider, transport events.EventTransport) (events.TransportCapabilities, error) {
	capabilities := events.CapabilitiesOf(transport)
	validated, err := events.NewTransportCapabilities(capabilities.Identity(), capabilities.Scope(), capabilities.Durable())
	if err != nil {
		return events.TransportCapabilities{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event transport capabilities are invalid")
	}
	if validated.Scope() != events.TransportScopeCrossProcess {
		return validated, nil
	}
	if providerIdentity != golem.PostgreSQL {
		return events.TransportCapabilities{}, fmt.Errorf("GOLEM_EVENT_CONFIG: cross-process event transport requires PostgreSQL")
	}
	if _, ok := transport.(events.RuntimeBindableTransport); !ok {
		return events.TransportCapabilities{}, fmt.Errorf("GOLEM_EVENT_CONFIG: cross-process event transport requires runtime binding")
	}
	return validated, nil
}

func validateAfterCommitHandler[A any](bindings golem.ApplicationBindings[A], handler func(context.Context, golem.AfterCommitFailure)) error {
	if handler != nil {
		return nil
	}
	for _, hook := range bindings.RuntimeHookInventory() {
		if hook.Phase == golem.HookAfterCommit {
			return fmt.Errorf("P4_RUNTIME_CONFIG: AfterCommitError is required when after-commit hooks are configured")
		}
	}
	return nil
}

// ForPrincipal resolves the principal on every call and reuses the cached
// policy set for an equal actor. Resolution or policy failure is never treated
// as system access.
func (app *App[P, A]) ForPrincipal(ctx context.Context, principal P) (*Caller[P, A], error) {
	actor, err := app.resolveActor(ctx, principal)
	if err != nil {
		return nil, err
	}
	policies, err := app.policySet(actor)
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeUnauthenticated, "begin", golem.ModelID{}, golem.FieldID{}, "principal policy could not be established", err)
	}
	execution := app.nextExecution.Add(1)
	if execution == 0 {
		return nil, fmt.Errorf("P3_RUNTIME_EXECUTION: execution identity exhausted")
	}
	auditID := ""
	if app.auditPrincipal != nil {
		auditID = app.auditPrincipal(principal)
	}
	return &Caller[P, A]{app: app, policies: policies, actor: actor, execution: execution, executor: databaseExecution(app.database), auditID: auditID, principal: principal}, nil
}

func (app *App[P, A]) policySet(actor A) (*policyruntime.Set, error) {
	build := func() (*policyruntime.Set, error) {
		constructor := policyruntime.Build[A]
		if mutationHistoryWriterRequired(app.registry) {
			constructor = policyruntime.BuildHistorical[A]
		}
		return constructor(policyruntime.BuildRequest[A]{Bindings: app.bindings, Actor: actor, Registry: app.registry, Provider: app.provider, Capabilities: app.capabilities})
	}
	if app.policyCache == nil {
		return build()
	}
	key, ok := policyCacheKey(actor, app.snapshotActor, app.policyCacheKey)
	if !ok {
		return build()
	}
	return app.policyCache.get(key, build)
}

// InvalidatePolicies drops every cached policy set and ends every open event
// stream with CodeSubscriptionResync and reason POLICY_CHANGED, so later callers
// and replacement streams use current policies. Call it after changing data or
// code that policies depend on. It is a no-op on a nil App.
func (app *App[P, A]) InvalidatePolicies() {
	if app == nil {
		return
	}
	if app.policyCache != nil {
		app.policyCache.invalidate()
	}
	app.endEventStreams(events.FailureWithReason(events.CodeSubscriptionResync, events.ReasonPolicyChanged, ""))
}

// AuthenticatePrincipal resolves and snapshots the principal exactly as
// ForPrincipal does and returns the same error when either step fails. It
// builds no policy, opens no transaction, and issues no SQL of its own.
func (app *App[P, A]) AuthenticatePrincipal(ctx context.Context, principal P) error {
	_, err := app.resolveActor(ctx, principal)
	return err
}

func (app *App[P, A]) resolveActor(ctx context.Context, principal P) (A, error) {
	var zero A
	if app == nil || ctx == nil {
		return zero, golem.RuntimeReadError(golem.CodeUnauthenticated, "begin", golem.ModelID{}, golem.FieldID{}, "principal could not be resolved", fmt.Errorf("nil application or context"))
	}
	resolved, err := app.resolvePrincipal(ctx, principal)
	if err != nil {
		return zero, golem.RuntimeReadError(golem.CodeUnauthenticated, "begin", golem.ModelID{}, golem.FieldID{}, "principal could not be resolved", err)
	}
	actor, err := snapshotActor(resolved, app.snapshotActor)
	if err != nil {
		return zero, golem.RuntimeReadError(golem.CodeUnauthenticated, "begin", golem.ModelID{}, golem.FieldID{}, "principal actor could not be snapshotted", err)
	}
	return actor, nil
}

// System returns the unrestricted capability for app. Reads and writes through it
// apply no caller policy and run no caller hooks. A nil App yields a zero System
// whose operations fail.
func (app *App[P, A]) System() System[P, A] {
	if app == nil {
		return System[P, A]{}
	}
	return System[P, A]{app: app, executor: databaseExecution(app.database)}
}

// Prepare binds a caller request to the exact schema fingerprint and execution
// policy set. It performs no SQL and exposes no internal request representation.
func (caller *Caller[P, A]) Prepare(request golem.FrozenReadRequest) (PreparedRead, error) {
	if caller == nil || caller.app == nil || caller.policies == nil || caller.execution == 0 {
		return PreparedRead{}, golem.RuntimeReadError(golem.CodeUnauthenticated, "read", request.ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	bound, err := readbind.Request(request, caller.app.registry, caller.app.providers)
	if refused, ok := publicBindReasonError(caller.app.registry, operationName(request.Operation()), request.ModelID(), err); ok {
		return PreparedRead{}, refused
	}
	if err != nil {
		return PreparedRead{}, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read request is invalid", err)
	}
	if _, ok := caller.policies.Policy(bound.ModelID()); !ok {
		if refused, ok := policyUnavailableReadError(operationName(request.Operation()), request.ModelID(), caller.policies.PolicyError(bound.ModelID())); ok {
			return PreparedRead{}, refused
		}
		return PreparedRead{}, golem.RuntimeReadError(golem.CodeForbidden, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read is not permitted", fmt.Errorf("model policy is absent"))
	}
	if _, err := caller.executor.queryerFor(caller.app.database); err != nil {
		return PreparedRead{}, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read execution binding is unavailable", err)
	}
	return PreparedRead{request: bound, policies: caller.policies, executor: caller.executor}, nil
}

// Prepare binds a read request to the schema without caller policy. It performs
// no SQL. An invalid request is refused with CodeBadUserInput.
func (system System[P, A]) Prepare(request golem.FrozenReadRequest) (PreparedRead, error) {
	if system.app == nil {
		return PreparedRead{}, fmt.Errorf("P3_RUNTIME_SYSTEM: system capability is unavailable")
	}
	bound, err := readbind.Request(request, system.app.registry, system.app.providers)
	if refused, ok := publicBindReasonError(system.app.registry, operationName(request.Operation()), request.ModelID(), err); ok {
		return PreparedRead{}, refused
	}
	if err != nil {
		return PreparedRead{}, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read request is invalid", err)
	}
	if _, err := system.executor.queryerFor(system.app.database); err != nil {
		return PreparedRead{}, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read execution binding is unavailable", err)
	}
	return PreparedRead{request: bound, system: true, executor: system.executor}, nil
}

// CallerExecuteFrozenRead is the model-erased P3 execution seam used by the
// generated GraphQL adapter. It preserves the ordinary caller lifecycle:
// generated typed before hooks may transform the frozen request, every
// transformation is rebound before later hooks observe it, P3 owns all policy
// and SQL work, and generated typed after hooks receive only masked rows.
func CallerExecuteFrozenRead[P, A any](ctx context.Context, caller *Caller[P, A], request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	return callerExecuteFrozenRead(ctx, caller, request, nil)
}

func callerExecuteFrozenRead[P, A any](ctx context.Context, caller *Caller[P, A], request golem.FrozenReadRequest, admit func(golem.FrozenReadRequest, PreparedRead) error) ([]golem.RuntimeModelRow, error) {
	if caller == nil || caller.app == nil || ctx == nil {
		return nil, golem.RuntimeReadError(golem.CodeUnauthenticated, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	envelope, err := golem.RuntimeReadHookRequestFromFrozen(request)
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read request is invalid", err)
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	transformed, err := invokeReadBeforeHooks(hookContext, caller.app.bindings, envelope, func(value golem.RuntimeReadHookRequest) error {
		_, prepareErr := caller.Prepare(value.Request())
		return prepareErr
	})
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read hook rejected the operation", err)
	}
	prepared, err := caller.Prepare(transformed.Request())
	if err != nil {
		return nil, err
	}
	if admit != nil {
		if err := admit(transformed.Request(), prepared); err != nil {
			return nil, err
		}
	}
	rows, err := executeRuntimeRows(ctx, caller.app, prepared)
	if err != nil {
		return nil, err
	}
	found := len(rows) != 0
	switch prepared.Operation() {
	case golem.ReadFindUnique:
		if len(rows) == 0 {
			return nil, golem.RuntimeReadError(golem.CodeNotFound, "findUnique", prepared.ModelID(), golem.FieldID{}, "record not found", nil)
		}
		if len(rows) != 1 {
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, "findUnique", prepared.ModelID(), golem.FieldID{}, "unique read returned an invalid cardinality", fmt.Errorf("rows=%d", len(rows)))
		}
	case golem.ReadFindFirst:
		if len(rows) > 1 {
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, "findFirst", prepared.ModelID(), golem.FieldID{}, "first read returned an invalid cardinality", fmt.Errorf("rows=%d", len(rows)))
		}
	case golem.ReadFindMany:
	default:
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(prepared.Operation()), prepared.ModelID(), golem.FieldID{}, "operation is not row-shaped", nil)
	}
	if err := invokeReadResultHooks(hookContext, caller.app.bindings, golem.RuntimeReadHookRows(transformed, rows, found)); err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(prepared.Operation()), prepared.ModelID(), golem.FieldID{}, "read hook rejected the result", err)
	}
	return rows, nil
}

// ExecuteFrozenRead is the method form of CallerExecuteFrozenRead.
func (caller *Caller[P, A]) ExecuteFrozenRead(ctx context.Context, request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	return CallerExecuteFrozenRead(ctx, caller, request)
}

func executeRuntimeRows[P, A any](ctx context.Context, app *App[P, A], prepared PreparedRead) (result []golem.RuntimeModelRow, resultErr error) {
	if app == nil || ctx == nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, "read", prepared.ModelID(), golem.FieldID{}, "read execution is unavailable", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, observation := beginExecutionObservation(ctx, app, prepared.executor, prepared.ModelID(), observe.KindRead, readObservationOperation(prepared.Operation()))
	defer func() { finishObservation(observation, resultErr) }()
	planned, err := preparePlan(prepared, app.registry, app.readLimits.plan)
	if err != nil {
		return nil, publicPlanError(prepared, err)
	}
	executed, err := executePlan(ctx, app, prepared.executor, prepared.Operation(), planned)
	if err != nil {
		return nil, err
	}
	rows := make([]golem.RuntimeModelRow, len(executed))
	for index := range executed {
		rows[index] = executed[index].row
	}
	return rows, nil
}

// CallerFindMany is the generic execution primitive used by generated model
// clients. Application code normally calls caller.Posts.FindMany instead.
func CallerFindMany[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (resultRows []golem.Row[M], resultErr error) {
	if caller == nil || caller.app == nil {
		return nil, golem.RuntimeReadError(golem.CodeUnauthenticated, "findMany", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	ctx, observation := beginExecutionObservation(ctx, caller.app, caller.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadFindMany)
	defer func() { finishObservation(observation, resultErr) }()
	prepared, err := prepareCallerFindMany(ctx, caller, descriptor, options)
	if err != nil {
		return nil, err
	}
	rows, err := executePreparedRows(ctx, caller.app, prepared, descriptor)
	if err != nil {
		return nil, err
	}
	result := golem.RuntimeFindManyHookResult(rows)
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	if err := invokeReadHookObserved(hookContext, caller.app, caller.executor, caller.app.bindings, descriptor.Metadata().ModelID(), golem.ReadFindMany, golem.HookFindMany, golem.HookAfter, result); err != nil {
		return nil, err
	}
	return rows, nil
}

// SystemFindMany is the unrestricted form of CallerFindMany: it applies no caller
// policy and runs no read hooks. Generated system model clients call it.
func SystemFindMany[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (resultRows []golem.Row[M], resultErr error) {
	ctx, observation := beginExecutionObservation(ctx, system.app, system.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadFindMany)
	defer func() { finishObservation(observation, resultErr) }()
	frozen, err := golem.FreezeFindMany(descriptor, options...)
	if err != nil {
		return nil, err
	}
	prepared, err := system.Prepare(frozen)
	if err != nil {
		return nil, err
	}
	return executeRows(ctx, system.app, prepared, descriptor)
}

// CallerFindFirst returns the first row of the model in descriptor that caller
// may read and options select, and whether one was found. Caller policy and read
// hooks apply. Generated model clients call it; application code normally calls
// the client's FindFirst.
func CallerFindFirst[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (resultRow golem.Row[M], resultFound bool, resultErr error) {
	if caller == nil || caller.app == nil {
		return golem.Row[M]{}, false, golem.RuntimeReadError(golem.CodeUnauthenticated, "findFirst", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	ctx, observation := beginExecutionObservation(ctx, caller.app, caller.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadFindFirst)
	defer func() { finishObservation(observation, resultErr) }()
	prepared, err := prepareCallerFindFirst(ctx, caller, descriptor, options)
	if err != nil {
		return golem.Row[M]{}, false, err
	}
	rows, err := executePreparedRows(ctx, caller.app, prepared, descriptor)
	if err != nil {
		return golem.Row[M]{}, false, err
	}
	found := len(rows) != 0
	var row golem.Row[M]
	if found {
		row = rows[0]
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	result := golem.RuntimeFindFirstHookResult(row, found)
	if err := invokeReadHookObserved(hookContext, caller.app, caller.executor, caller.app.bindings, descriptor.Metadata().ModelID(), golem.ReadFindFirst, golem.HookFindFirst, golem.HookAfter, result); err != nil {
		return golem.Row[M]{}, false, err
	}
	return row, found, nil
}

// SystemFindFirst is the unrestricted form of CallerFindFirst: it applies no
// caller policy and runs no read hooks.
func SystemFindFirst[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (resultRow golem.Row[M], resultFound bool, resultErr error) {
	ctx, observation := beginExecutionObservation(ctx, system.app, system.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadFindFirst)
	defer func() { finishObservation(observation, resultErr) }()
	frozen, err := golem.FreezeFindFirst(descriptor, options...)
	if err != nil {
		return golem.Row[M]{}, false, err
	}
	prepared, err := system.Prepare(frozen)
	if err != nil {
		return golem.Row[M]{}, false, err
	}
	rows, err := executeRows(ctx, system.app, prepared, descriptor)
	if err != nil || len(rows) == 0 {
		return golem.Row[M]{}, false, err
	}
	return rows[0], true, nil
}

// CallerFindUnique returns the row selector identifies if caller may read it.
// Caller policy and read hooks apply. It fails with CodeNotFound when no readable
// row matches. Generated model clients call it.
func CallerFindUnique[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (resultRow golem.Row[M], resultErr error) {
	_, resultRow, resultErr = callerFindUniqueExecuted(ctx, caller, descriptor, selector, options...)
	return resultRow, resultErr
}

func callerFindUniqueExecuted[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (result executedRow, resultRow golem.Row[M], resultErr error) {
	result, resultRow, _, resultErr = callerFindUniquePreparedExecuted(ctx, caller, descriptor, selector, options...)
	return result, resultRow, resultErr
}

func callerFindUniquePreparedExecuted[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (result executedRow, resultRow golem.Row[M], prepared preparedReadStatement, resultErr error) {
	if caller == nil || caller.app == nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, golem.RuntimeReadError(golem.CodeUnauthenticated, "findUnique", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	ctx, observation := beginExecutionObservation(ctx, caller.app, caller.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadFindUnique)
	defer func() { finishObservation(observation, resultErr) }()
	prepared, err := prepareCallerFindUnique(ctx, caller, descriptor, selector, options)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	executed, row, err := executePreparedUnique(ctx, caller.app, prepared, descriptor)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	hookResult := golem.RuntimeFindOneHookResult(row)
	if err := invokeReadHookObserved(hookContext, caller.app, caller.executor, caller.app.bindings, descriptor.Metadata().ModelID(), golem.ReadFindUnique, golem.HookFindOne, golem.HookAfter, hookResult); err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	return executed, row, prepared, nil
}

// SystemFindUnique is the unrestricted form of CallerFindUnique: it applies no
// caller policy and runs no read hooks. It fails with CodeNotFound when no row
// matches.
func SystemFindUnique[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (resultRow golem.Row[M], resultErr error) {
	_, resultRow, resultErr = systemFindUniqueExecuted(ctx, system, descriptor, selector, options...)
	return resultRow, resultErr
}

func systemFindUniqueExecuted[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (result executedRow, resultRow golem.Row[M], resultErr error) {
	result, resultRow, _, resultErr = systemFindUniquePreparedExecuted(ctx, system, descriptor, selector, options...)
	return result, resultRow, resultErr
}

func systemFindUniquePreparedExecuted[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (result executedRow, resultRow golem.Row[M], prepared preparedReadStatement, resultErr error) {
	ctx, observation := beginExecutionObservation(ctx, system.app, system.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadFindUnique)
	defer func() { finishObservation(observation, resultErr) }()
	frozen, err := golem.FreezeFindUnique(descriptor, selector, options...)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	bound, err := system.Prepare(frozen)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	prepared, err = prepareReadStatement(system.app, bound)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	executed, row, err := executePreparedUnique(ctx, system.app, prepared, descriptor)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, preparedReadStatement{}, err
	}
	return executed, row, prepared, nil
}

// CallerCount returns the number of rows caller may read that match options.
// Generated model clients call it.
func CallerCount[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (result int64, resultErr error) {
	if caller == nil || caller.app == nil {
		return 0, golem.RuntimeReadError(golem.CodeUnauthenticated, "count", descriptor.Metadata().ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	ctx, observation := beginExecutionObservation(ctx, caller.app, caller.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadCount)
	defer func() { finishObservation(observation, resultErr) }()
	counting := *caller
	counting.policies = caller.policies.AggregateView()
	prepared, err := prepareCallerCount(&counting, descriptor, options)
	if err != nil {
		return 0, err
	}
	return executePreparedCount(ctx, caller.app, prepared)
}

// SystemCount is the unrestricted form of CallerCount.
func SystemCount[P, A, M any](ctx context.Context, system System[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (result int64, resultErr error) {
	ctx, observation := beginExecutionObservation(ctx, system.app, system.executor, descriptor.Metadata().ModelID(), observe.KindRead, observe.OperationReadCount)
	defer func() { finishObservation(observation, resultErr) }()
	frozen, err := golem.FreezeCount(descriptor, options...)
	if err != nil {
		return 0, err
	}
	prepared, err := system.Prepare(frozen)
	if err != nil {
		return 0, err
	}
	return executeCount(ctx, system.app, prepared)
}

// preparedReadStatement retains typed authority and the exact rendered
// statement, but is never public.
type preparedReadStatement struct {
	prepared  PreparedRead
	plan      readplan.Plan
	statement readsql.Statement
}

func prepareCallerFindMany[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options []golem.ReadOption[M]) (preparedReadStatement, error) {
	prepared, err := prepareCallerFindManyRead(ctx, caller, descriptor, options)
	if err != nil {
		return preparedReadStatement{}, err
	}
	return prepareReadStatement(caller.app, prepared)
}

// prepareCallerFindManyRead runs the ordinary findMany hook and authorization
// admission without rendering a statement. Semantic ranking stops here because
// its row statement is derived from the plan only after ranking.
func prepareCallerFindManyRead[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options []golem.ReadOption[M]) (PreparedRead, error) {
	if _, err := golem.FreezeFindMany(descriptor, options...); err != nil {
		return PreparedRead{}, err
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	hookRequest := golem.RuntimeFindManyHookRequest(options)
	if err := invokeReadHookObserved(hookContext, caller.app, caller.executor, caller.app.bindings, descriptor.Metadata().ModelID(), golem.ReadFindMany, golem.HookFindMany, golem.HookBefore, hookRequest); err != nil {
		return PreparedRead{}, err
	}
	frozen, err := golem.FreezeFindMany(descriptor, hookRequest.Options()...)
	if err != nil {
		return PreparedRead{}, err
	}
	return caller.Prepare(frozen)
}

func prepareCallerFindFirst[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options []golem.ReadOption[M]) (preparedReadStatement, error) {
	if _, err := golem.FreezeFindFirst(descriptor, options...); err != nil {
		return preparedReadStatement{}, err
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	hookRequest := golem.RuntimeFindFirstHookRequest(options)
	if err := invokeReadHookObserved(hookContext, caller.app, caller.executor, caller.app.bindings, descriptor.Metadata().ModelID(), golem.ReadFindFirst, golem.HookFindFirst, golem.HookBefore, hookRequest); err != nil {
		return preparedReadStatement{}, err
	}
	frozen, err := golem.FreezeFindFirst(descriptor, hookRequest.Options()...)
	if err != nil {
		return preparedReadStatement{}, err
	}
	return prepareCallerReadStatement(caller, frozen)
}

func prepareCallerFindUnique[P, A, M any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options []golem.ReadOption[M]) (preparedReadStatement, error) {
	if _, err := golem.FreezeFindUnique(descriptor, selector, options...); err != nil {
		return preparedReadStatement{}, err
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	hookRequest := golem.RuntimeFindOneHookRequest(selector, options)
	if err := invokeReadHookObserved(hookContext, caller.app, caller.executor, caller.app.bindings, descriptor.Metadata().ModelID(), golem.ReadFindUnique, golem.HookFindOne, golem.HookBefore, hookRequest); err != nil {
		return preparedReadStatement{}, err
	}
	frozen, err := golem.FreezeFindUnique(descriptor, hookRequest.Selector(), hookRequest.Options()...)
	if err != nil {
		return preparedReadStatement{}, err
	}
	return prepareCallerReadStatement(caller, frozen)
}

func prepareCallerCount[P, A, M any](caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options []golem.ReadOption[M]) (preparedReadStatement, error) {
	frozen, err := golem.FreezeCount(descriptor, options...)
	if err != nil {
		return preparedReadStatement{}, err
	}
	return prepareCallerReadStatement(caller, frozen)
}

func prepareCallerReadStatement[P, A any](caller *Caller[P, A], frozen golem.FrozenReadRequest) (preparedReadStatement, error) {
	prepared, err := caller.Prepare(frozen)
	if err != nil {
		return preparedReadStatement{}, err
	}
	return prepareReadStatement(caller.app, prepared)
}

func prepareReadStatement[P, A any](app *App[P, A], prepared PreparedRead) (preparedReadStatement, error) {
	planned, err := preparePlan(prepared, app.registry, app.readLimits.plan)
	if err != nil {
		return preparedReadStatement{}, publicPlanError(prepared, err)
	}
	statement, err := readsql.Render(planned, app.registry, app.provider, app.capabilities)
	if err != nil {
		message := "read plan could not be rendered"
		if prepared.Operation() == golem.ReadCount {
			message = "count plan could not be rendered"
		}
		return preparedReadStatement{}, publicReadRenderError(operationName(prepared.Operation()), prepared.ModelID(), message, err)
	}
	return preparedReadStatement{prepared: prepared, plan: planned, statement: statement}, nil
}

func invokeReadHook[A any](ctx context.Context, bindings golem.ApplicationBindings[A], model golem.ModelID, readOperation golem.ReadOperation, hookOperation golem.HookOperation, phase golem.HookPhase, payload any) error {
	if err := invokeHooks(ctx, bindings, model, hookOperation, phase, payload); err != nil {
		return golem.RuntimeReadError(golem.CodeBadUserInput, operationName(readOperation), model, golem.FieldID{}, "read hook rejected the operation", err)
	}
	return nil
}

func invokeReadHookObserved[P, A any](ctx context.Context, app *App[P, A], executor *executionBinding, bindings golem.ApplicationBindings[A], model golem.ModelID, readOperation golem.ReadOperation, hookOperation golem.HookOperation, phase golem.HookPhase, payload any) (resultErr error) {
	ctx, observation := beginExecutionObservationPhase(ctx, app, executor, model, observe.KindHook, hookObservationOperation(hookOperation), hookObservationPhase(phase))
	defer func() { finishObservation(observation, resultErr) }()
	return invokeReadHook(ctx, bindings, model, readOperation, hookOperation, phase, payload)
}

func executeRows[P, A, M any](ctx context.Context, app *App[P, A], prepared PreparedRead, descriptor golem.ModelDescriptor[M]) (result []golem.Row[M], resultErr error) {
	if app == nil || ctx == nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, "read", prepared.ModelID(), golem.FieldID{}, "read execution is unavailable", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	statement, err := prepareReadStatement(app, prepared)
	if err != nil {
		return nil, err
	}
	return executePreparedRows(ctx, app, statement, descriptor)
}

func executePreparedRows[P, A, M any](ctx context.Context, app *App[P, A], prepared preparedReadStatement, descriptor golem.ModelDescriptor[M]) (result []golem.Row[M], resultErr error) {
	executed, err := executeRenderedPlan(ctx, app, prepared.prepared.executor, prepared.prepared.Operation(), prepared.plan, prepared.statement)
	if err != nil {
		return nil, err
	}
	result = make([]golem.Row[M], len(executed))
	for index, item := range executed {
		result[index], err = golem.RuntimeTypedReadRow(descriptor, item.row)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func executePreparedUnique[P, A, M any](ctx context.Context, app *App[P, A], prepared preparedReadStatement, descriptor golem.ModelDescriptor[M]) (executedRow, golem.Row[M], error) {
	executed, err := executeRenderedPlan(ctx, app, prepared.prepared.executor, prepared.prepared.Operation(), prepared.plan, prepared.statement)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, err
	}
	if len(executed) == 0 {
		return executedRow{}, golem.Row[M]{}, golem.RuntimeReadError(golem.CodeNotFound, "findUnique", prepared.prepared.ModelID(), golem.FieldID{}, "record not found", nil)
	}
	if len(executed) != 1 {
		return executedRow{}, golem.Row[M]{}, golem.RuntimeReadError(golem.CodeBadUserInput, "findUnique", prepared.prepared.ModelID(), golem.FieldID{}, "unique read returned an invalid cardinality", fmt.Errorf("rows=%d", len(executed)))
	}
	row, err := golem.RuntimeTypedReadRow(descriptor, executed[0].row)
	if err != nil {
		return executedRow{}, golem.Row[M]{}, err
	}
	return executed[0], row, nil
}

type executedRow struct {
	row    golem.RuntimeModelRow
	record evaluate.Record
	values map[policyir.FieldID]readdecode.Cell
	counts map[readOccurrenceKey]int64
	// batchKeys holds private correlation values appended by a row-shaped
	// batch statement when the caller did not select the child key.
	batchKeys  map[policyir.FieldID]policyir.Value
	correlated map[readOccurrenceKey][]executedRow
}

type readOccurrenceKey struct {
	field      policyir.FieldID
	occurrence readir.OccurrenceID
}

func relationKey(relation readplan.Relation) readOccurrenceKey {
	return readOccurrenceKey{field: relation.FieldID(), occurrence: relation.OccurrenceID()}
}
func countKey(count readplan.RelationCount) readOccurrenceKey {
	return readOccurrenceKey{field: count.FieldID(), occurrence: count.OccurrenceID()}
}

func executePlan[P, A any](ctx context.Context, app *App[P, A], executor *executionBinding, operation golem.ReadOperation, planned readplan.Plan) ([]executedRow, error) {
	statement, err := readsql.Render(planned, app.registry, app.provider, app.capabilities)
	if err != nil {
		return nil, publicReadRenderError(operationName(operation), golem.ModelID(planned.ModelID()), "read plan could not be rendered", err)
	}
	return executeRenderedPlan(ctx, app, executor, operation, planned, statement)
}

func executeRenderedPlan[P, A any](ctx context.Context, app *App[P, A], executor *executionBinding, operation golem.ReadOperation, planned readplan.Plan, statement readsql.Statement) ([]executedRow, error) {
	decoder, err := readdecode.New(planned, app.registry, app.provider)
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read decoder could not be built", err)
	}
	if callErr := executor.requireAdmitted(ctx); callErr != nil {
		return nil, callErr
	}
	queryer, err := executor.queryerFor(app.database)
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read execution binding is unavailable", err)
	}
	databaseRows, err := queryer.QueryxContext(ctx, statement.SQL(), statement.Args()...)
	if err != nil {
		return nil, golem.RuntimeReadError(readFaultCode(err, app.backend), operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read execution failed", err)
	}
	result := make([]executedRow, 0)
	correlatedColumns := statement.CorrelatedColumns()
	relationPlans := make(map[readOccurrenceKey]readplan.Relation, len(planned.Relations()))
	for _, relation := range planned.Relations() {
		relationPlans[relationKey(relation)] = relation
	}
	for databaseRows.Next() {
		scan := decoder.NewScan()
		correlatedSlots := make([]sql.NullString, len(correlatedColumns))
		destinations := scan.Destinations()
		for index := range correlatedSlots {
			destinations = append(destinations, &correlatedSlots[index])
		}
		if err := databaseRows.Scan(destinations...); err != nil {
			databaseRows.Close()
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read row scan failed", err)
		}
		decoded, err := scan.Decode()
		if err != nil {
			databaseRows.Close()
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read row decode failed", err)
		}
		values := make(map[policyir.FieldID]readdecode.Cell, len(decoded))
		for _, cell := range decoded {
			values[cell.FieldID()] = cell
		}
		decodedCounts, err := scan.RelationCounts()
		if err != nil {
			databaseRows.Close()
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "relation-count decode failed", err)
		}
		counts := make(map[readOccurrenceKey]int64, len(decodedCounts))
		for _, count := range decodedCounts {
			counts[readOccurrenceKey{field: count.FieldID(), occurrence: count.OccurrenceID()}] = count.Value()
		}
		correlated := make(map[readOccurrenceKey][]executedRow, len(correlatedColumns))
		for index, column := range correlatedColumns {
			if !correlatedSlots[index].Valid {
				databaseRows.Close()
				return nil, fmt.Errorf("P3_RUNTIME_CORRELATED: model=%x relation=%x: correlated to-many JSON is NULL", planned.ModelID(), column.RelationID())
			}
			key := readOccurrenceKey{field: column.FieldID(), occurrence: column.OccurrenceID()}
			relation, ok := relationPlans[key]
			if !ok || relation.RelationID() != column.RelationID() {
				databaseRows.Close()
				return nil, fmt.Errorf("P3_RUNTIME_CORRELATED: model=%x relation=%x: statement relation is absent from plan", planned.ModelID(), column.RelationID())
			}
			decodedRows, decodeErr := readdecode.Correlated(relation.Child(), app.registry, app.provider, correlatedSlots[index].String)
			if decodeErr != nil {
				databaseRows.Close()
				return nil, fmt.Errorf("P3_RUNTIME_CORRELATED: model=%x relation=%x: %w", planned.ModelID(), column.RelationID(), decodeErr)
			}
			children := make([]executedRow, len(decodedRows))
			for childIndex, decodedRow := range decodedRows {
				childValues := make(map[policyir.FieldID]readdecode.Cell, len(decodedRow.Cells()))
				for _, cell := range decodedRow.Cells() {
					childValues[cell.FieldID()] = cell
				}
				childCounts := make(map[readOccurrenceKey]int64, len(decodedRow.RelationCounts()))
				for _, count := range decodedRow.RelationCounts() {
					childCounts[readOccurrenceKey{field: count.FieldID(), occurrence: count.OccurrenceID()}] = count.Value()
				}
				children[childIndex] = executedRow{values: childValues, counts: childCounts}
			}
			if take, present := relation.Child().Take(); present && take < 0 {
				for left, right := 0, len(children)-1; left < right; left, right = left+1, right-1 {
					children[left], children[right] = children[right], children[left]
				}
			}
			correlated[key] = children
		}
		result = append(result, executedRow{values: values, counts: counts, correlated: correlated})
	}
	if err := databaseRows.Err(); err != nil {
		databaseRows.Close()
		return nil, golem.RuntimeReadError(readFaultCode(err, app.backend), operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read result stream failed", err)
	}
	if err := databaseRows.Close(); err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(planned.ModelID()), golem.FieldID{}, "read result stream could not be closed", err)
	}
	if statement.ReverseResult() {
		for left, right := 0, len(result)-1; left < right; left, right = left+1, right-1 {
			result[left], result[right] = result[right], result[left]
		}
	}
	if err := enforceDecodedResultLimit(operation, planned, golem.FieldID{}, len(result)); err != nil {
		return nil, err
	}

	return finishPlanRows(ctx, app, executor, operation, planned, result)
}

// finishPlanRows completes one already-decoded row-shaped plan. Keeping this
// separate from statement execution lets root and bounded batch statements use
// exactly the same nested loading, mask evaluation, and public-row builder.
func finishPlanRows[P, A any](ctx context.Context, app *App[P, A], executor *executionBinding, operation golem.ReadOperation, planned readplan.Plan, result []executedRow) ([]executedRow, error) {
	relations := planned.Relations()
	relationRows, err := executeRelationViews(ctx, app, executor, operation, planned, result, relations)
	if err != nil {
		return nil, err
	}
	hydrations := planned.Hydrations()
	hydrationRows, err := executeRelationViews(ctx, app, executor, operation, planned, result, hydrations)
	if err != nil {
		var public *golem.Error
		if errors.As(err, &public) && public.Code == golem.CodeLimitExceeded {
			public.Field = golem.FieldID{}
		}
		return nil, err
	}

	plannedFields := planned.Fields()
	plannedCounts := planned.RelationCounts()
	for rowIndex := range result {
		evaluatorFields := make([]evaluate.Field, 0, len(result[rowIndex].values)+len(hydrations))
		for _, field := range plannedFields {
			cell, ok := result[rowIndex].values[field.FieldID()]
			if ok {
				evaluatorFields = append(evaluatorFields, cell.EvaluatorField())
			}
		}
		// Only the policy-owned hydration view participates in parent mask
		// evaluation. Caller-filtered/paged public relation rows must never
		// change whether an otherwise identical field is visible.
		for hydrationIndex, hydration := range hydrations {
			children := hydrationRows[hydrationIndex][rowIndex]
			childRecords := make([]evaluate.Record, len(children))
			for index, child := range children {
				childRecords[index] = child.record
			}
			var field evaluate.Field
			if hydration.ToMany() {
				field, err = evaluate.ToManyField(hydration.FieldID(), hydration.TargetModelID(), childRecords...)
			} else {
				field, err = evaluate.ToOneField(hydration.FieldID(), hydration.TargetModelID(), childRecords...)
			}
			if err != nil {
				return nil, err
			}
			evaluatorFields = append(evaluatorFields, field)
		}
		record, recordErr := evaluate.NewRecord(planned.ModelID(), evaluatorFields...)
		if recordErr != nil {
			return nil, recordErr
		}
		publicCells := make([]golem.RuntimeReadCell, 0, len(plannedFields)+len(relations))
		publicCounts := make([]golem.RuntimeRelationCountCell, 0, len(plannedCounts))
		publicOccurrences := make([]golem.RuntimeOccurrenceCell, 0, len(relations))
		for _, field := range plannedFields {
			cell, ok := result[rowIndex].values[field.FieldID()]
			if !ok || !cell.Public() {
				continue
			}
			visible, visibilityErr := fieldVisible(field.Mask, record, app.providers)
			if visibilityErr != nil {
				return nil, maskInvariantError(planned.ModelID(), cell.FieldID(), "field", visibilityErr)
			}
			if !visible {
				publicCells = append(publicCells, golem.RuntimeNullReadCell(golem.FieldID(cell.FieldID())))
			} else {
				publicCells = append(publicCells, cell.RuntimeCell())
			}
		}
		for relationIndex, relation := range relations {
			if !relation.Public() {
				continue
			}
			visible, visibilityErr := fieldVisible(relation.Mask, record, app.providers)
			if visibilityErr != nil {
				return nil, maskInvariantError(planned.ModelID(), relation.FieldID(), "relation", visibilityErr)
			}
			if !visible {
				if relation.OccurrenceID() == 0 {
					publicCells = append(publicCells, golem.RuntimeNullReadCell(golem.FieldID(relation.FieldID())))
				} else {
					publicOccurrences = append(publicOccurrences, golem.RuntimeNullOccurrenceCell(golem.FieldID(relation.FieldID()), golem.RuntimeOccurrenceID(relation.OccurrenceID())))
				}
				continue
			}
			children := relationRows[relationIndex][rowIndex]
			if relation.ToMany() {
				rows := make([]golem.RuntimeModelRow, len(children))
				for index, child := range children {
					rows[index] = child.row
				}
				if relation.OccurrenceID() == 0 {
					publicCells = append(publicCells, golem.RuntimeToManyReadCell(golem.FieldID(relation.FieldID()), rows))
				} else {
					publicOccurrences = append(publicOccurrences, golem.RuntimeToManyOccurrenceCell(golem.FieldID(relation.FieldID()), golem.RuntimeOccurrenceID(relation.OccurrenceID()), rows))
				}
			} else if len(children) == 0 {
				if relation.OccurrenceID() == 0 {
					publicCells = append(publicCells, golem.RuntimeNullReadCell(golem.FieldID(relation.FieldID())))
				} else {
					publicOccurrences = append(publicOccurrences, golem.RuntimeNullOccurrenceCell(golem.FieldID(relation.FieldID()), golem.RuntimeOccurrenceID(relation.OccurrenceID())))
				}
			} else {
				if relation.OccurrenceID() == 0 {
					publicCells = append(publicCells, golem.RuntimeToOneReadCell(golem.FieldID(relation.FieldID()), children[0].row))
				} else {
					publicOccurrences = append(publicOccurrences, golem.RuntimeToOneOccurrenceCell(golem.FieldID(relation.FieldID()), golem.RuntimeOccurrenceID(relation.OccurrenceID()), children[0].row))
				}
			}
		}
		for _, count := range plannedCounts {
			value, ok := result[rowIndex].counts[countKey(count)]
			if !ok {
				return nil, fmt.Errorf("P3_RUNTIME_COUNT: model=%x relation=%x: selected relation count was not decoded", planned.ModelID(), count.RelationID())
			}
			visible, visibilityErr := fieldVisible(count.Mask, record, app.providers)
			if visibilityErr != nil {
				return nil, maskInvariantError(planned.ModelID(), count.FieldID(), "relation count", visibilityErr)
			}
			if !visible {
				if count.OccurrenceID() == 0 {
					publicCounts = append(publicCounts, golem.RuntimeNullRelationCountCell(golem.FieldID(count.FieldID()), golem.RelationID(count.RelationID())))
				} else {
					publicCounts = append(publicCounts, golem.RuntimeNullRelationCountOccurrenceCell(golem.FieldID(count.FieldID()), golem.RelationID(count.RelationID()), golem.RuntimeOccurrenceID(count.OccurrenceID())))
				}
			} else {
				if count.OccurrenceID() == 0 {
					publicCounts = append(publicCounts, golem.RuntimePresentRelationCountCell(golem.FieldID(count.FieldID()), golem.RelationID(count.RelationID()), value))
				} else {
					publicCounts = append(publicCounts, golem.RuntimePresentRelationCountOccurrenceCell(golem.FieldID(count.FieldID()), golem.RelationID(count.RelationID()), golem.RuntimeOccurrenceID(count.OccurrenceID()), value))
				}
			}
		}
		result[rowIndex].record = record
		result[rowIndex].row, err = golem.RuntimeModelReadRowWithOccurrences(golem.ModelID(planned.ModelID()), publicCells, publicCounts, publicOccurrences)
		if err != nil {
			return nil, err
		}
		identity, identityErr := plannedRowIdentity(app, planned, plannedFields, result[rowIndex].values, record)
		if identityErr != nil {
			return nil, identityErr
		}
		result[rowIndex].row = golem.RuntimeModelRowWithIdentity(result[rowIndex].row, identity)
	}
	return result, nil
}

func executeRelationViews[P, A any](ctx context.Context, app *App[P, A], executor *executionBinding, operation golem.ReadOperation, parent readplan.Plan, result []executedRow, relations []readplan.Relation) ([][][]executedRow, error) {
	relationRows := make([][][]executedRow, len(relations))
	for relationIndex, relation := range relations {
		relationRows[relationIndex] = make([][]executedRow, len(result))
		endpoint, ok := app.registry.RelationEndpoint(golem.ModelID(parent.ModelID()), golem.FieldID(relation.FieldID()), golem.RelationID(relation.RelationID()))
		if !ok || policyir.ModelID(endpoint.TargetModelID()) != relation.TargetModelID() {
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(operation), golem.ModelID(parent.ModelID()), golem.FieldID(relation.FieldID()), "relation plan no longer matches the schema", nil)
		}
		forcedStrategy, forced := forcedRelationLoadStrategy(ctx)
		if !forced && readsql.ChooseRelationStrategy(parent, relation, app.registry, app.provider) == readsql.RelationCorrelated && correlatedPayloadAvailable(result, relation) {
			children, correlatedErr := finishCorrelatedRelation(ctx, app, executor, operation, relation, result)
			if correlatedErr != nil {
				return nil, correlatedErr
			}
			if !relation.ToMany() {
				for _, rows := range children {
					if len(rows) > 1 {
						return nil, fmt.Errorf("P3_RUNTIME_CARDINALITY: model=%x field=%x: to-one relation returned more than one row", parent.ModelID(), relation.FieldID())
					}
				}
			}
			relationRows[relationIndex] = children
			continue
		}
		if relation.ToMany() {
			strategy := relationLoadBatched
			if forced {
				strategy = forcedStrategy
			}
			var children [][]executedRow
			var batchErr error
			switch strategy {
			case relationLoadBatched:
				children, batchErr = executeToManyBatch(ctx, app, executor, operation, parent, relation, endpoint, result)
			case relationLoadCorrelatedOracle:
				children, batchErr = executeToManyCorrelatedOracle(ctx, app, executor, operation, parent, relation, endpoint, result)
			default:
				batchErr = fmt.Errorf("P3_RUNTIME_RELATION_STRATEGY: unknown relation load strategy")
			}
			if batchErr != nil {
				return nil, batchErr
			}
			relationRows[relationIndex] = children
			continue
		}
		children, batchErr := executeToOneBatch(ctx, app, executor, operation, parent, relation, endpoint, result)
		if batchErr != nil {
			return nil, batchErr
		}
		for rowIndex := range children {
			if len(children[rowIndex]) > 1 {
				return nil, fmt.Errorf("P3_RUNTIME_CARDINALITY: model=%x field=%x: to-one relation returned more than one row", parent.ModelID(), relation.FieldID())
			}
		}
		relationRows[relationIndex] = children
	}
	return relationRows, nil
}

func fieldVisible(mask func() (policyir.Condition, bool), record evaluate.Record, providers policyir.ProviderSet) (bool, error) {
	condition, conditional := mask()
	if !conditional {
		return true, nil
	}
	visible, err := evaluate.Condition(condition, record, providers)
	return visible, err
}

func maskInvariantError(model policyir.ModelID, field policyir.FieldID, kind string, cause error) error {
	return fmt.Errorf("P3_RUNTIME_MASK: model=%x field=%x: %s authorization dependencies were incomplete: %w", model, field, kind, cause)
}

func relationCorrelation[P, A any](app *App[P, A], child readplan.Plan, endpoint schema.RelationEndpoint, parent map[policyir.FieldID]readdecode.Cell) (policyir.Condition, bool, error) {
	resolver := policysql.SchemaResolver(app.registry)
	conditions := make([]policyir.Condition, 0, len(endpoint.Correlation()))
	for _, pair := range endpoint.Correlation() {
		cell, ok := parent[policyir.FieldID(pair.ParentFieldID())]
		if !ok {
			return policyir.Condition{}, false, fmt.Errorf("parent correlation field %x was not loaded", pair.ParentFieldID())
		}
		if cell.IsNull() {
			return policyir.Condition{}, true, nil
		}
		value, ok := cell.PolicyValue()
		if !ok {
			return policyir.Condition{}, false, fmt.Errorf("parent correlation field %x has no scalar policy value", pair.ParentFieldID())
		}
		field, ok := resolver.Field(app.provider, child.ModelID(), policyir.FieldID(pair.ChildFieldID()))
		if !ok {
			return policyir.Condition{}, false, fmt.Errorf("child correlation field %x is absent", pair.ChildFieldID())
		}
		operand, operandErr := policyir.OneOperand(value)
		if operandErr != nil {
			return policyir.Condition{}, false, operandErr
		}
		requirements, shapeErr := policyoperator.ValidateShape(policyir.OperatorEqual, policyoperator.Shape{Node: policyir.ConditionScalar, FieldType: field.Type, Operand: operand, Mode: policyir.ComparisonSensitive, Providers: resolver.Providers()})
		if shapeErr != nil {
			return policyir.Condition{}, false, shapeErr
		}
		condition, conditionErr := policyir.NewScalar(child.ModelID(), policyir.FieldID(pair.ChildFieldID()), field.Type, policyir.OperatorEqual, policyir.ComparisonSensitive, operand, requirements)
		if conditionErr != nil {
			return policyir.Condition{}, false, conditionErr
		}
		conditions = append(conditions, condition)
	}
	if len(conditions) == 0 {
		return policyir.Condition{}, false, fmt.Errorf("relation has no correlation pairs")
	}
	if len(conditions) == 1 {
		return conditions[0], false, nil
	}
	result, err := policyir.NewLogical(child.ModelID(), policyir.LogicalAnd, conditions)
	return result, false, err
}

func executeCount[P, A any](ctx context.Context, app *App[P, A], prepared PreparedRead) (result int64, resultErr error) {
	statement, err := prepareReadStatement(app, prepared)
	if err != nil {
		return 0, err
	}
	return executePreparedCount(ctx, app, statement)
}

func executePreparedCount[P, A any](ctx context.Context, app *App[P, A], prepared preparedReadStatement) (result int64, resultErr error) {
	if callErr := prepared.prepared.executor.requireAdmitted(ctx); callErr != nil {
		return 0, callErr
	}
	queryer, err := prepared.prepared.executor.queryerFor(app.database)
	if err != nil {
		return 0, golem.RuntimeReadError(golem.CodeBadUserInput, "count", prepared.prepared.ModelID(), golem.FieldID{}, "count execution binding is unavailable", err)
	}
	if err := sqlx.GetContext(ctx, queryer, &result, prepared.statement.SQL(), prepared.statement.Args()...); err != nil {
		return 0, golem.RuntimeReadError(readFaultCode(err, app.backend), "count", prepared.prepared.ModelID(), golem.FieldID{}, "count execution failed", err)
	}
	return result, nil
}

func preparePlan(prepared PreparedRead, registry *schema.Registry, limits readplan.Limits) (readplan.Plan, error) {
	if prepared.system {
		return readplan.System(prepared.request, registry, limits)
	}
	return readplan.Caller(prepared.request, registry, prepared.policies, limits)
}

func enforceDecodedResultLimit(operation golem.ReadOperation, planned readplan.Plan, field golem.FieldID, rows int) error {
	maximum := planned.ResultLimit()
	if maximum == 0 || rows <= maximum {
		return nil
	}
	limit := golem.LimitTake
	if field != (golem.FieldID{}) {
		limit = golem.LimitFanout
	}
	return publicLimit(operationName(operation), golem.ModelID(planned.ModelID()), limit, maximum, field, nil)
}

func publicPlanError(prepared PreparedRead, cause error) error {
	if refused, ok := policyUnavailableReadError(operationName(prepared.Operation()), prepared.ModelID(), cause); ok {
		return refused
	}
	if public, ok := publicReadPlanError(operationName(prepared.Operation()), prepared.ModelID(), prepared.request, cause); ok {
		return public
	}
	return golem.RuntimeReadError(golem.CodeBadUserInput, operationName(prepared.Operation()), prepared.ModelID(), golem.FieldID{}, "read request could not be planned", cause)
}

func validateInventory[A any](bindings golem.ApplicationBindings[A], descriptors golem.ApplicationDescriptors, registry *schema.Registry) error {
	models := descriptors.Models()
	if len(models) == 0 {
		return fmt.Errorf("P3_RUNTIME_INVENTORY: no generated model descriptors")
	}
	modelSet := make(map[golem.ModelID]struct{}, len(models))
	for _, model := range models {
		id := model.ModelID()
		if id == (golem.ModelID{}) || !registry.HasModel(id) {
			return fmt.Errorf("P3_RUNTIME_INVENTORY: descriptor model is absent from schema")
		}
		if _, duplicate := modelSet[id]; duplicate {
			return fmt.Errorf("P3_RUNTIME_INVENTORY: duplicate descriptor model")
		}
		modelSet[id] = struct{}{}
	}
	policies := bindings.PolicyInventory()
	if len(policies) != len(modelSet) {
		return fmt.Errorf("P3_RUNTIME_INVENTORY: every model requires exactly one policy")
	}
	for _, model := range policies {
		if _, ok := modelSet[model]; !ok {
			return fmt.Errorf("P3_RUNTIME_INVENTORY: policy model is absent from descriptors")
		}
	}
	for _, hook := range bindings.RuntimeHookInventory() {
		if _, ok := modelSet[hook.Model]; !ok {
			return fmt.Errorf("P3_RUNTIME_INVENTORY: hook model is absent from descriptors")
		}
		switch hook.Operation {
		case golem.HookFindOne, golem.HookFindFirst, golem.HookFindMany,
			golem.HookCreate, golem.HookUpdate, golem.HookDelete, golem.HookUpdateMany, golem.HookDeleteMany:
		default:
			return fmt.Errorf("P3_RUNTIME_INVENTORY: hook operation is invalid")
		}
		switch hook.Phase {
		case golem.HookBefore, golem.HookAfter, golem.HookAfterCommit:
		default:
			return fmt.Errorf("P3_RUNTIME_INVENTORY: hook phase is invalid")
		}
	}
	return nil
}

func providerSet(registry *schema.Registry) (policyir.ProviderSet, error) {
	values := make([]policyir.Provider, 0, 2)
	for _, provider := range registry.Providers() {
		value, ok := internalProvider(provider)
		if !ok {
			return 0, fmt.Errorf("unknown provider %q", provider)
		}
		values = append(values, value)
	}
	return policyir.NewProviderSet(values...)
}

func proveCapabilities(ctx context.Context, database *sqlx.DB, backend providerhandle.Operations, fingerprint [32]byte, poolWidth ...int) (policysql.CapabilityProof, error) {
	width := database.Stats().MaxOpenConnections
	if width < 1 {
		width = 2
	}
	if len(poolWidth) != 0 {
		width = poolWidth[0]
	}
	return backend.VerifiedPoolPolicyCapabilityProof(ctx, database, fingerprint, width)
}

func selectedPhysicalSchema(bundle golem.SchemaBundle, provider golem.Provider) (physical.PhysicalSchema, error) {
	return migration.BundlePhysicalSchema(bundle, provider)
}

func verifyPhysical(ctx context.Context, database *sqlx.DB, backend providerhandle.Operations, expected physical.PhysicalSchema) error {
	return backend.Verify(ctx, database, expected)
}

func internalProvider(provider golem.Provider) (policyir.Provider, bool) {
	switch provider {
	case golem.SQLite:
		return policyir.ProviderSQLite, true
	case golem.PostgreSQL:
		return policyir.ProviderPostgreSQL, true
	default:
		return 0, false
	}
}

func externalOperation(operation readir.Operation) golem.ReadOperation {
	switch operation {
	case readir.FindUnique:
		return golem.ReadFindUnique
	case readir.FindFirst:
		return golem.ReadFindFirst
	case readir.FindMany:
		return golem.ReadFindMany
	case readir.Count:
		return golem.ReadCount
	default:
		return 0
	}
}

func operationName(operation golem.ReadOperation) string {
	switch operation {
	case golem.ReadFindUnique:
		return "findUnique"
	case golem.ReadFindFirst:
		return "findFirst"
	case golem.ReadFindMany:
		return "findMany"
	case golem.ReadCount:
		return "count"
	default:
		return "read"
	}
}

func plannedRowIdentity[P, A any](app *App[P, A], planned readplan.Plan, plannedFields []readplan.Field, values map[policyir.FieldID]readdecode.Cell, record evaluate.Record) (golem.RuntimeRowIdentity, error) {
	model, ok := app.registry.Model(golem.ModelID(planned.ModelID()))
	if !ok || len(model.PrimaryKey()) == 0 {
		return golem.RuntimeRowIdentity{}, nil
	}
	key := model.PrimaryKey()
	fields := make([]golem.FieldID, len(key))
	cells := make([]golem.RuntimeReadCell, len(key))
	for index, primary := range key {
		field := policyir.FieldID(primary)
		cell, present := values[field]
		if !present {
			return golem.RuntimeRowIdentity{}, nil
		}
		for _, planField := range plannedFields {
			if planField.FieldID() != field {
				continue
			}
			visible, err := fieldVisible(planField.Mask, record, app.providers)
			if err != nil {
				return golem.RuntimeRowIdentity{}, maskInvariantError(planned.ModelID(), field, "field", err)
			}
			if !visible {
				return golem.RuntimeRowIdentity{}, fmt.Errorf("P3_RUNTIME_IDENTITY: model=%x field=%x: primary-key field is masked for a row that was read", planned.ModelID(), field)
			}
		}
		fields[index] = golem.FieldID(field)
		cells[index] = cell.RuntimeCell()
	}
	identity, err := golem.RuntimeNewRowIdentity(fields, cells)
	if err != nil {
		return golem.RuntimeRowIdentity{}, fmt.Errorf("P3_RUNTIME_IDENTITY: model=%x: %w", planned.ModelID(), err)
	}
	return identity, nil
}
