package runtime

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	eventcodec "github.com/eleven-am/golem/go/internal/event/codec"
	typedvalue "github.com/eleven-am/golem/go/internal/event/typedvalue"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	"github.com/eleven-am/golem/go/internal/policy/dependency"
	"github.com/eleven-am/golem/go/internal/policy/evaluate"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	policynormalize "github.com/eleven-am/golem/go/internal/policy/normalize"
	policyoperator "github.com/eleven-am/golem/go/internal/policy/operator"
	policyresolve "github.com/eleven-am/golem/go/internal/policy/resolve"
	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
	readplan "github.com/eleven-am/golem/go/internal/read/plan"
	"github.com/eleven-am/golem/go/internal/subscription"
)

// ValidatedEvent is a decoded event whose values have been checked against the
// model's event schema. EventFactory.Build receives it.
type ValidatedEvent = typedvalue.ValidatedEvent

// EventFactory builds the typed event value for one subscription-enabled model.
// Generated code implements it; applications do not implement it.
type EventFactory interface {
	ModelID() golem.ModelID
	EventSchemaDigest() golem.EventSchemaDigest
	Build(ValidatedEvent) (any, error)
}

// PackageEventFactories holds the event factories of one generated package,
// tagged with its generation digest.
type PackageEventFactories struct {
	generation golem.SchemaDigest
	factories  []EventFactory
}

// EventFactoryRegistry holds one event factory per subscription-enabled model of
// one schema generation. Generated Open passes it in Config.EventFactories.
type EventFactoryRegistry struct {
	generation golem.SchemaDigest
	factories  map[golem.ModelID]EventFactory
}

// GeneratedPackageEventFactories groups one generated package's event factories
// under its generation digest. It is called by generated code; applications do
// not call it directly.
func GeneratedPackageEventFactories(generation golem.SchemaDigest, factories ...EventFactory) PackageEventFactories {
	return PackageEventFactories{generation: generation, factories: append([]EventFactory(nil), factories...)}
}

// GeneratedEventFactoryRegistry merges package factories that share the expected
// generation into one registry, failing with GOLEM_EVENT_CONFIG on a mismatch,
// an incomplete factory or a duplicated model. It is called by generated code;
// applications do not call it directly.
func GeneratedEventFactoryRegistry(expected golem.SchemaDigest, packages ...PackageEventFactories) (EventFactoryRegistry, error) {
	if expected == (golem.SchemaDigest{}) {
		return EventFactoryRegistry{}, fmt.Errorf("GOLEM_EVENT_CONFIG: generated event factory generation is absent")
	}
	result := EventFactoryRegistry{generation: expected, factories: make(map[golem.ModelID]EventFactory)}
	for packageIndex, pkg := range packages {
		if pkg.generation != expected {
			return EventFactoryRegistry{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event factory package %d has a different generation", packageIndex)
		}
		for _, factory := range pkg.factories {
			if factory == nil || factory.ModelID() == (golem.ModelID{}) || factory.EventSchemaDigest() == (golem.EventSchemaDigest{}) {
				return EventFactoryRegistry{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event factory package %d is incomplete", packageIndex)
			}
			if _, duplicate := result.factories[factory.ModelID()]; duplicate {
				return EventFactoryRegistry{}, fmt.Errorf("GOLEM_EVENT_CONFIG: event factory model is duplicated")
			}
			result.factories[factory.ModelID()] = factory
		}
	}
	return result, nil
}

// GenerationDigest returns the schema generation the registry was built for.
func (registry EventFactoryRegistry) GenerationDigest() golem.SchemaDigest {
	return registry.generation
}
func (registry EventFactoryRegistry) modelIDs() []golem.ModelID {
	result := make([]golem.ModelID, 0, len(registry.factories))
	for model := range registry.factories {
		result = append(result, model)
	}
	return result
}
func (registry EventFactoryRegistry) build(model golem.ModelID, input ValidatedEvent) (any, error) {
	factory := registry.factories[model]
	if factory == nil {
		return nil, fmt.Errorf("GOLEM_EVENT_CODEC: generated event factory is unavailable")
	}
	return factory.Build(input)
}

// RuntimeBuildValidatedEvent builds the typed event value for input using the
// factory registered for its model in registry. It fails with
// GOLEM_EVENT_CODEC when input is empty or no factory is registered. The input
// is sealed by an internal constructor, so callers cannot supply raw model IDs,
// identity components, rows or bytes. It is called by the golem event
// evaluator and generated adapters; applications do not call it directly.
func RuntimeBuildValidatedEvent(registry EventFactoryRegistry, input ValidatedEvent) (any, error) {
	metadata := input.Metadata()
	if metadata.EventID() == (golem.EventID{}) || metadata.ModelID() == (golem.ModelID{}) {
		return nil, fmt.Errorf("GOLEM_EVENT_CODEC: validated event value is absent")
	}
	return registry.build(metadata.ModelID(), input)
}

type callerEventSubscription[P any] struct {
	context         context.Context
	principal       P
	model           golem.ModelID
	readRequest     golem.FrozenReadRequest
	originalWhere   *policyir.Condition
	metadata        golem.EventModelMetadata
	entitySelected  bool
	judge           *eventJudgeSpec
	factObservation *policyir.Fingerprint
	readAfterReady  bool
}

type callerEventStream[E any] struct{ stream *subscription.Stream[any] }

func (stream *callerEventStream[E]) Recv(ctx context.Context) (E, error) {
	var zero E
	if stream == nil || stream.stream == nil {
		return zero, events.Failure(events.CodeSubscriptionCancelled)
	}
	value, err := stream.stream.Recv(ctx)
	if err != nil {
		return zero, err
	}
	typed, ok := value.(E)
	if !ok {
		_ = stream.stream.Close()
		return zero, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	return typed, nil
}

func (stream *callerEventStream[E]) Close() error {
	if stream == nil || stream.stream == nil {
		return nil
	}
	return stream.stream.Close()
}

// CallerEvents is the generated caller-only typed stream entry point. It
// performs all fallible request binding and the model-read gate before hub
// registration. The retained state contains only an owned principal snapshot
// and immutable, schema-bound request data; no caller execution survives.
func CallerEvents[P, A, M, E any](ctx context.Context, caller *Caller[P, A], descriptor golem.ModelDescriptor[M], options ...golem.EventOption[M]) (golem.EventStream[E], error) {
	if ctx == nil || caller == nil || caller.app == nil || caller.execution == 0 {
		return nil, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: caller execution is unavailable")
	}
	request, err := golem.RuntimeFreezeEventOptions(descriptor, options...)
	if err != nil {
		return nil, err
	}
	return CallerFrozenEvents[P, A, E](ctx, caller, request)
}

// CallerFrozenEvents is the model-erased generated GraphQL handoff. The
// request must already have crossed Golem's sealed event-option/operation
// binder; this function shares every admission, authorization, hub, and typed
// factory step with the ordinary generated Go client entry point.
func CallerFrozenEvents[P, A, E any](ctx context.Context, caller *Caller[P, A], request golem.FrozenEventRequest) (golem.EventStream[E], error) {
	if ctx == nil || caller == nil || caller.app == nil || caller.execution == 0 || request.ModelID() == (golem.ModelID{}) {
		return nil, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: caller execution or frozen request is unavailable")
	}
	metadata, ok := caller.app.eventRegistry.Lookup(request.ModelID())
	if !ok || metadata.ModelID() != request.ModelID() || caller.app.eventTransport == nil {
		return nil, fmt.Errorf("GOLEM_EVENT_CONFIG: generated event stream is unavailable")
	}
	readRequest, entitySelected, err := eventReadRequest(caller.app.registry, request, metadata)
	if err != nil {
		return nil, err
	}
	return callerFrozenReadEvents[P, A, E](ctx, caller, readRequest, entitySelected, frozenEventRecheck(request), request.ReadAfterReady())
}

// CallerFrozenReadEvents opens an event stream for caller that delivers each
// change as a fresh read of readRequest, including its relations and counts.
// The request's where predicate is kept separately and re-applied after every
// read hook, so hooks cannot remove the subscription filter. Computed fields are
// resolved per event and nothing is cached across events. When entitySelected
// is true each event carries the read entity; otherwise it carries only the
// row identity. It is called by the
// generated GraphQL subscription adapter; applications do not call it
// directly.
func CallerFrozenReadEvents[P, A, E any](ctx context.Context, caller *Caller[P, A], readRequest golem.FrozenReadRequest, entitySelected bool) (golem.EventStream[E], error) {
	return callerFrozenReadEvents[P, A, E](ctx, caller, readRequest, entitySelected, eventRecheck{}, false)
}

func callerFrozenReadEvents[P, A, E any](ctx context.Context, caller *Caller[P, A], readRequest golem.FrozenReadRequest, entitySelected bool, recheck eventRecheck, readAfterReady bool) (golem.EventStream[E], error) {
	if ctx == nil || caller == nil || caller.app == nil || caller.execution == 0 || readRequest.ModelID() == (golem.ModelID{}) || readRequest.Operation() != golem.ReadFindMany {
		return nil, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: caller execution or frozen event read is unavailable")
	}
	metadata, ok := caller.app.eventRegistry.Lookup(readRequest.ModelID())
	if !ok || metadata.ModelID() != readRequest.ModelID() || caller.app.eventTransport == nil {
		return nil, fmt.Errorf("GOLEM_EVENT_CONFIG: generated event stream is unavailable")
	}
	if err := validateEventMetadata(caller.app.registry, metadata); err != nil {
		return nil, err
	}
	if readAfterReady && (caller.app.dependencyWriter == ([16]byte{}) || caller.app.eventTransportABI.Scope() != events.TransportScopeProcessLocal) {
		return nil, events.Failf(events.CodeSubscriptionInvalid, "read-after-ready requires the dependency evidence writer and a process-local event transport")
	}
	principal, err := snapshotEventPrincipal(caller.principal, caller.app.snapshotPrincipal)
	if err != nil {
		return nil, err
	}
	initial, err := caller.app.ForPrincipal(ctx, principal)
	if err != nil {
		return nil, events.Failure(events.CodeSubscriptionRevalidation)
	}
	prepared, err := initial.Prepare(readRequest)
	if err != nil {
		return nil, err
	}
	model := readRequest.ModelID()
	policy, present := initial.policies.Policy(policyir.ModelID(model))
	if !present {
		if refused, ok := policyUnavailableReadError("events", model, initial.policies.PolicyError(policyir.ModelID(model))); ok {
			return nil, refused
		}
		return nil, golem.RuntimeReadError(golem.CodeForbidden, "events", model, golem.FieldID{}, "read is not permitted", nil)
	}
	rowConstraint, err := policyresolve.RowConstraint(policy, policyir.ActionRead, policyir.ModelID(model))
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeForbidden, "events", model, golem.FieldID{}, "read is not permitted", err)
	}
	if truth, constant := rowConstraint.Constant(); constant && !truth {
		return nil, golem.RuntimeReadError(golem.CodeForbidden, "events", model, golem.FieldID{}, "read is not permitted", nil)
	}
	planned, err := preparePlan(prepared, caller.app.registry, caller.app.readLimits.plan)
	if err != nil {
		return nil, publicPlanError(prepared, err)
	}
	var originalWhere *policyir.Condition
	coverage := []policyir.Condition{rowConstraint}
	if bound, exists := prepared.request.Where(); exists {
		originalWhere = &bound
		coverage = append(coverage, bound)
	}
	caller.app.observeDeleteCoverage(ctx, model, coverage...)
	key, err := caller.app.eventSubscriberKey(model, metadata, originalWhere, planned)
	if err != nil {
		return nil, events.Failure(events.CodeSubscriptionInvalid)
	}
	state := &callerEventSubscription[P]{
		context: ctx, principal: principal, model: model, readRequest: readRequest,
		originalWhere: originalWhere, metadata: metadata, entitySelected: entitySelected,
		judge:          caller.app.newEventJudgeSpec(initial, model, metadata, originalWhere),
		readAfterReady: readAfterReady,
	}
	dependents, err := caller.app.openEventDependencies(ctx, initial, state)
	if err != nil {
		return nil, err
	}
	release, err := caller.app.reserveSubscription(principal)
	if err != nil {
		dependents.closeAll()
		return nil, err
	}
	hub, err := caller.app.eventHub(model)
	if err != nil {
		release()
		dependents.closeAll()
		return nil, err
	}
	stream, err := hub.SubscribeWithState(ctx, key, state, func(any, error) {
		release()
		dependents.closeAll()
	})
	if err != nil {
		release()
		dependents.closeAll()
		return nil, err
	}
	if dependents.visibility != nil {
		cut, err := captureDependencyCut(ctx, caller.app.database, caller.app.provider)
		if err != nil {
			_ = stream.Close()
			return nil, events.Failure(events.CodeSubscriptionRevalidation)
		}
		dependents.establishDependencyCut(cut)
	}
	dependents.attach(stream)
	caller.app.startEventRecheck(stream, state, recheck)
	caller.app.reportSubscriberWithoutPublisher(ctx)
	return &callerEventStream[E]{stream: stream}, nil
}

func eventReadRequest(registry *schema.Registry, request golem.FrozenEventRequest, metadata golem.EventModelMetadata) (golem.FrozenReadRequest, bool, error) {
	if err := validateEventMetadata(registry, metadata); err != nil || metadata.ModelID() != request.ModelID() {
		return golem.FrozenReadRequest{}, false, fmt.Errorf("GOLEM_EVENT_CONFIG: generated event identity and active schema differ")
	}
	selected := request.Selection()
	entitySelected := len(selected) != 0
	if len(selected) == 0 {
		selected = metadata.IdentityFields()
	}
	selection := make([]golem.RuntimeReadSelectionInput, len(selected))
	for index, fieldID := range selected {
		field, present := registry.Field(request.ModelID(), fieldID)
		if !present || field.Kind() == compilerir.FieldRelation {
			return golem.FrozenReadRequest{}, false, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: event selection field %d is not a stored scalar", index)
		}
		selection[index] = golem.RuntimeReadSelectionInput{Kind: golem.RuntimeReadScalar, Field: fieldID}
	}
	input := golem.RuntimeReadRequestInput{
		Operation: golem.ReadFindMany, Model: request.ModelID(), Selection: selection,
		Projection: golem.ProjectionSelect,
	}
	if where, present := request.Where(); present {
		input.Where = &where
	}
	readRequest, err := golem.RuntimeFreezeReadRequest(input)
	if err != nil {
		return golem.FrozenReadRequest{}, false, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: %w", err)
	}
	return readRequest, entitySelected, nil
}

func validateEventMetadata(registry *schema.Registry, metadata golem.EventModelMetadata) error {
	if registry == nil {
		return fmt.Errorf("GOLEM_EVENT_CONFIG: active schema is unavailable")
	}
	model, ok := registry.Model(metadata.ModelID())
	if !ok || !model.SubscriptionsEnabled() || !equalPublicFields(model.PrimaryKey(), metadata.IdentityFields()) {
		return fmt.Errorf("GOLEM_EVENT_CONFIG: generated event identity and active schema differ")
	}
	return nil
}

func equalPublicFields(left, right []golem.FieldID) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func (app *App[P, A]) eventSubscriberKey(model golem.ModelID, metadata golem.EventModelMetadata, where *policyir.Condition, planned readplan.Plan) (subscription.SubscriberKey, error) {
	sequence := app.nextSubscription.Add(1)
	var unique [8]byte
	binary.BigEndian.PutUint64(unique[:], sequence)
	principal, err := subscription.NewCanonicalIdentity("golem.subscription.principal.v1", unique[:])
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	membership, err := subscription.NewCanonicalIdentity("golem.subscription.membership.v1", unique[:])
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	generation := app.registry.GenerationDigest()
	policy, err := subscription.NewCanonicalIdentity("golem.subscription.policy.v1", generation[:])
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	filterBytes, err := eventFilterCanonical(model, where)
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	filter, err := subscription.NewCanonicalIdentity("golem.subscription.filter.v1", filterBytes)
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	selection, err := subscription.NewCanonicalIdentity("golem.subscription.selection.v1", joinFieldIdentities(metadata.IdentityFields(), plannedPublicFields(planned)))
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	dependencies, err := subscription.NewCanonicalIdentity("golem.subscription.dependencies.v1", planDependencyIdentity(planned))
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	eventSchema := metadata.EventSchemaDigest()
	encoder, err := subscription.NewCanonicalIdentity("golem.subscription.encoder.v1", eventSchema[:])
	if err != nil {
		return subscription.SubscriberKey{}, err
	}
	return subscription.NewSubscriberKey(subscription.SubscriberKeyInput{
		Generation: app.registry.GenerationDigest(), Model: model, Principal: principal,
		PolicyGeneration: policy, Filter: filter, Selection: selection,
		Dependencies: dependencies, EncoderShape: encoder, Membership: membership,
		Shareable: false,
	})
}

func eventFilterCanonical(model golem.ModelID, where *policyir.Condition) ([]byte, error) {
	if where != nil {
		return policyir.CanonicalCondition(*where)
	}
	truth, err := policyir.NewConstant(policyir.ModelID(model), true)
	if err != nil {
		return nil, err
	}
	return policyir.CanonicalCondition(truth)
}

func plannedPublicFields(plan readplan.Plan) []golem.FieldID {
	result := make([]golem.FieldID, 0)
	for _, field := range plan.Fields() {
		if field.Public() {
			result = append(result, golem.FieldID(field.FieldID()))
		}
	}
	return result
}

func joinFieldIdentities(groups ...[]golem.FieldID) []byte {
	var result []byte
	for _, fields := range groups {
		for _, field := range fields {
			result = append(result, field[:]...)
		}
		result = append(result, 0xff)
	}
	return result
}

func planDependencyIdentity(plan readplan.Plan) []byte {
	var result []byte
	var appendPlan func(readplan.Plan)
	appendPlan = func(item readplan.Plan) {
		model := golem.ModelID(item.ModelID())
		result = append(result, model[:]...)
		for _, field := range item.Fields() {
			fieldID := golem.FieldID(field.FieldID())
			result = append(result, fieldID[:]...)
			if field.Public() {
				result = append(result, 1)
			} else {
				result = append(result, 0)
			}
		}
		for _, relation := range item.Hydrations() {
			fieldID := golem.FieldID(relation.FieldID())
			result = append(result, fieldID[:]...)
			appendPlan(relation.Child())
		}
	}
	appendPlan(plan)
	if len(result) == 0 {
		return []byte{0}
	}
	return result
}

func (app *App[P, A]) eventHub(model golem.ModelID) (*subscription.ModelHub[any], error) {
	app.eventMu.Lock()
	defer app.eventMu.Unlock()
	if hub := app.eventHubs[model]; hub != nil {
		return hub, nil
	}
	metadata, ok := app.eventRegistry.Lookup(model)
	if !ok || metadata.EventSchemaDigest() == (golem.EventSchemaDigest{}) {
		return nil, events.Failure(events.CodeEventConfig)
	}
	hub, err := subscription.NewModelHub(subscription.Config[any]{
		Generation: app.registry.GenerationDigest(), EventSchema: metadata.EventSchemaDigest(), Model: model, Limits: app.eventLimits,
		Source: func(ctx context.Context, request events.Subscription) (events.Stream, error) {
			return app.eventTransport.Subscribe(ctx, request)
		},
		PrepareNotice: func(ctx context.Context, notice events.Notice, retained []any) any {
			return app.prepareEventNotice(ctx, notice, metadata, retained)
		},
		EvaluateState: func(ctx context.Context, notice events.Notice, _ subscription.SubscriberKey, retained any, shared any) (subscription.Evaluation[any], error) {
			if member, isDependency := retained.(*eventDependencyMember); isDependency && member != nil {
				return app.evaluateDependency(ctx, member, shared)
			}
			state, ok := retained.(*callerEventSubscription[P])
			if !ok || state == nil {
				return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
			}
			return app.evaluateEvent(ctx, state, shared)
		},
		Clone:    func(value any) (any, error) { return value, nil },
		Observer: app.eventObserver,
	})
	if err != nil {
		return nil, err
	}
	app.eventHubs[model] = hub
	return hub, nil
}

func (app *App[P, A]) evaluateEvent(ctx context.Context, state *callerEventSubscription[P], sharedValue any) (subscription.Evaluation[any], error) {
	if ctx == nil || state == nil || state.context == nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	eventContext, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(state.context, cancel)
	defer func() {
		stop()
		cancel()
	}()
	if state.context.Err() != nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionCancelled)
	}
	shared, ok := sharedValue.(*eventNoticeShared)
	if !ok || shared == nil || shared.failed {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	envelope := shared.envelope
	if envelope.ResolvedEventSchemaDigest() != state.metadata.EventSchemaDigest() || envelope.ModelID() != state.metadata.ModelID() {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	exited := false
	if state.judge != nil && (envelope.Action() == golem.EventCreated || envelope.Action() == golem.EventUpdated) {
		verdict, verdictErr := shared.verdict(state.judge)
		if verdictErr != nil {
			return subscription.Evaluation[any]{}, verdictErr
		}
		if verdict == deleteFalse {
			if envelope.Action() != golem.EventUpdated {
				return subscription.Suppress[any](events.SuppressionFiltered), nil
			}
			if app.exitUnseen(shared, state) {
				return subscription.Suppress[any](events.SuppressionFiltered), nil
			}
			exited = true
		}
	}
	fresh, err := app.ForPrincipal(eventContext, state.principal)
	if err != nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionRevalidation)
	}
	if fresh.policies.PolicyError(policyir.ModelID(state.model)) != nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionRevalidation)
	}
	fact := envelope.Fact()
	identity, ok := fact.AfterIdentity()
	if envelope.Action() == golem.EventDeleted {
		identity, ok = fact.BeforeIdentity()
	}
	if !ok || !eventIdentityMatches(identity, state.metadata.IdentityFields()) {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	identityValues, err := eventIdentityValues(app, identity)
	if err != nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	var entity *golem.RuntimeModelRow
	version := fact.RowVersion()
	action := envelope.Action()
	switch envelope.Action() {
	case golem.EventCreated, golem.EventUpdated:
		if !exited {
			row, delivered, readErr := app.readEventEntity(eventContext, fresh, state, identity)
			if errors.Is(readErr, policyruntime.ErrPolicyUnavailable) {
				return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionRevalidation)
			}
			if readErr != nil {
				return subscription.Evaluation[any]{}, readErr
			}
			if delivered && state.entitySelected {
				entity = &row
			}
			exited = !delivered && envelope.Action() == golem.EventUpdated
			if !delivered && !exited {
				return subscription.Suppress[any](events.SuppressionFiltered), nil
			}
		}
		if exited {
			action = golem.EventExited
			_, delivered, exitErr := app.evaluateDeletedEvent(eventContext, fresh, state, fact, identity)
			if exitErr != nil {
				return subscription.Evaluation[any]{}, exitErr
			}
			if !delivered {
				return subscription.Suppress[any](events.SuppressionFiltered), nil
			}
		}
	case golem.EventDeleted:
		suppressed, delivered, deleteErr := app.evaluateDeletedEvent(eventContext, fresh, state, fact, identity)
		if deleteErr != nil {
			return subscription.Evaluation[any]{}, deleteErr
		}
		if !delivered {
			return suppressed, nil
		}
	default:
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	wireSchema := envelope.EventSchemaDigest()
	validated, err := typedvalue.New(typedvalue.Metadata{
		EventID: envelope.EventID(), Action: action, CausationID: envelope.CausationID(),
		Ordinal: envelope.TransactionOrdinal(), RecordedAt: envelope.RecordedAt(),
		Generation: envelope.GenerationDigest(), EventSchema: wireSchema, HasEventSchema: true, Version: version,
		ResolvedEventSchema: envelope.ResolvedEventSchemaDigest(), ModelID: envelope.ModelID(),
	}, identityValues, entity)
	if err != nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	value, err := RuntimeBuildValidatedEvent(app.eventFactories, validated)
	if err != nil {
		return subscription.Evaluation[any]{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	return subscription.Deliver(value), nil
}

func eventNoticeMatchesEnvelope(notice events.Notice, envelope eventcodec.Envelope) bool {
	return notice.Valid() && notice.EventID() == envelope.EventID() &&
		notice.GenerationDigest() == envelope.GenerationDigest() && notice.ModelID() == envelope.ModelID() &&
		notice.EventSchemaDigest() == envelope.ResolvedEventSchemaDigest() &&
		notice.Action() == envelope.Action() && notice.CausationID() == envelope.CausationID() &&
		notice.TransactionOrdinal() == envelope.TransactionOrdinal()
}

func eventIdentityMatches(identity mutationdecode.Identity, expected []golem.FieldID) bool {
	components := identity.Components()
	if len(components) != len(expected) {
		return false
	}
	for index, component := range components {
		if component.IsNull() || golem.FieldID(component.FieldID()) != expected[index] {
			return false
		}
	}
	return true
}

func eventIdentityValues[P, A any](app *App[P, A], identity mutationdecode.Identity) ([]any, error) {
	components := identity.Components()
	result := make([]any, len(components))
	for index, component := range components {
		value, present := component.PolicyValue()
		if !present {
			return nil, fmt.Errorf("event identity is NULL")
		}
		public, err := runtimePublicPolicyValue(app, value)
		if err != nil {
			return nil, err
		}
		result[index] = public
	}
	return result, nil
}

func (app *App[P, A]) readEventEntity(ctx context.Context, caller *Caller[P, A], state *callerEventSubscription[P], identity mutationdecode.Identity) (golem.RuntimeModelRow, bool, error) {
	policy, present := caller.policies.Policy(policyir.ModelID(state.model))
	if !present {
		return golem.RuntimeModelRow{}, false, nil
	}
	constraint, err := policyresolve.RowConstraint(policy, policyir.ActionRead, policyir.ModelID(state.model))
	if err != nil {
		return golem.RuntimeModelRow{}, false, nil
	}
	if truth, constant := constraint.Constant(); constant && !truth {
		return golem.RuntimeModelRow{}, false, nil
	}
	transformed, prepared, err := app.eventHookedRead(ctx, caller, state)
	if err != nil {
		return golem.RuntimeModelRow{}, false, err
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	planned, err := preparePlan(prepared, app.registry, app.readLimits.plan)
	if errors.Is(err, policyruntime.ErrPolicyUnavailable) {
		return golem.RuntimeModelRow{}, false, err
	}
	if err != nil {
		return golem.RuntimeModelRow{}, false, nil
	}
	identityCondition, err := eventIdentityCondition(app, policyir.ModelID(state.model), identity)
	if err != nil {
		return golem.RuntimeModelRow{}, false, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	planned, err = readplan.WithAdditionalWhere(planned, identityCondition)
	if err == nil {
		planned, err = readplan.WithMaximumTake(planned, 1)
	}
	if err != nil {
		return golem.RuntimeModelRow{}, false, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	rows, err := executePlan(ctx, app, caller.executor, golem.ReadFindMany, planned)
	if err != nil {
		return golem.RuntimeModelRow{}, false, events.Failure(events.CodeSubscriptionRevalidation)
	}
	if len(rows) > 1 {
		return golem.RuntimeModelRow{}, false, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	publicRows := make([]golem.RuntimeModelRow, len(rows))
	for index := range rows {
		publicRows[index] = rows[index].row
	}
	if err := invokeReadResultHooks(hookContext, app.bindings, golem.RuntimeReadHookRows(transformed, publicRows, len(rows) != 0)); err != nil {
		return golem.RuntimeModelRow{}, false, events.Failure(events.CodeSubscriptionRevalidation)
	}
	if len(rows) == 0 {
		return golem.RuntimeModelRow{}, false, nil
	}
	return rows[0].row, true, nil
}

func (app *App[P, A]) eventHookedRead(ctx context.Context, caller *Caller[P, A], state *callerEventSubscription[P]) (golem.RuntimeReadHookRequest, PreparedRead, error) {
	envelope, err := golem.RuntimeReadHookRequestFromFrozen(state.readRequest)
	if err != nil {
		return golem.RuntimeReadHookRequest{}, PreparedRead{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	transformed, err := invokeReadBeforeHooks(hookContext, app.bindings, envelope, func(value golem.RuntimeReadHookRequest) error {
		if value.Request().ModelID() != state.model || value.Request().Operation() != golem.ReadFindMany {
			return fmt.Errorf("event read hook changed operation identity")
		}
		_, prepareErr := caller.Prepare(value.Request())
		return prepareErr
	})
	if err != nil {
		return golem.RuntimeReadHookRequest{}, PreparedRead{}, events.Failure(events.CodeSubscriptionRevalidation)
	}
	prepared, err := caller.Prepare(transformed.Request())
	if err != nil {
		return golem.RuntimeReadHookRequest{}, PreparedRead{}, events.Failure(events.CodeSubscriptionRevalidation)
	}
	request, err := eventRequestWithOriginalWhere(prepared.request, state.originalWhere)
	if err != nil {
		return golem.RuntimeReadHookRequest{}, PreparedRead{}, events.Failure(events.CodeSubscriptionSourceClosed)
	}
	prepared.request = request
	return transformed, prepared, nil
}

func eventRequestWithOriginalWhere(request readir.Request, original *policyir.Condition) (readir.Request, error) {
	where, hasWhere := request.Where()
	if original != nil {
		if hasWhere {
			merged, err := policyir.NewLogical(request.ModelID(), policyir.LogicalAnd, []policyir.Condition{where, *original})
			if err != nil {
				return readir.Request{}, err
			}
			where, err = policynormalize.Condition(merged)
			if err != nil {
				return readir.Request{}, err
			}
		} else {
			where, hasWhere = *original, true
		}
	}
	input := readir.RequestInput{
		Operation: request.Operation(), Model: request.ModelID(), OrderBy: request.OrderBy(),
		Distinct: request.Distinct(), Selection: request.Selection(), Projection: request.ProjectionMode(),
		Omit: request.Omitted(),
	}
	if hasWhere {
		input.Where = &where
	}
	if take, present := request.Take(); present {
		input.Take = &take
	}
	if skip, present := request.Skip(); present {
		input.Skip = &skip
	}
	if selector, present := request.Selector(); present {
		input.Selector = &selector
	}
	if cursor, present := request.Cursor(); present {
		input.Cursor = &cursor
	}
	if seek, present := request.Seek(); present {
		input.Seek = &seek
	}
	return readir.NewRequest(input)
}

func eventIdentityCondition[P, A any](app *App[P, A], modelID policyir.ModelID, identity mutationdecode.Identity) (policyir.Condition, error) {
	modelFields := identity.Components()
	if len(modelFields) == 0 {
		return policyir.Condition{}, fmt.Errorf("event identity is empty")
	}
	return equalityCondition(app.registry, app.provider, modelID, modelFields)
}

func equalityCondition(registry *schema.Registry, provider policyir.Provider, model policyir.ModelID, components []mutationdecode.IdentityComponent) (policyir.Condition, error) {
	resolver := policysql.SchemaResolver(registry)
	conditions := make([]policyir.Condition, 0, len(components))
	for _, component := range components {
		value, present := component.PolicyValue()
		if !present {
			return policyir.Condition{}, fmt.Errorf("event identity component is NULL")
		}
		field, present := resolver.Field(provider, model, component.FieldID())
		if !present {
			return policyir.Condition{}, fmt.Errorf("event identity field is absent")
		}
		operand, err := policyir.OneOperand(value)
		if err != nil {
			return policyir.Condition{}, err
		}
		requirements, err := policyoperator.ValidateShape(policyir.OperatorEqual, policyoperator.Shape{
			Node: policyir.ConditionScalar, FieldType: field.Type, Operand: operand,
			Mode: policyir.ComparisonSensitive, Providers: resolver.Providers(),
		})
		if err != nil {
			return policyir.Condition{}, err
		}
		condition, err := policyir.NewScalar(model, component.FieldID(), field.Type, policyir.OperatorEqual, policyir.ComparisonSensitive, operand, requirements)
		if err != nil {
			return policyir.Condition{}, err
		}
		conditions = append(conditions, condition)
	}
	if len(conditions) == 1 {
		return conditions[0], nil
	}
	return policyir.NewLogical(model, policyir.LogicalAnd, conditions)
}

func (app *App[P, A]) deletedRelationCovered(model golem.ModelID, entry dependency.Entry, covered map[golem.FieldID]bool) bool {
	if entry.Kind() != dependency.Relation {
		return false
	}
	relationField, ok := app.registry.Field(model, golem.FieldID(entry.FieldID()))
	if !ok {
		return false
	}
	relationID, ok := relationField.RelationID()
	if !ok {
		return false
	}
	endpoint, forward := app.registry.ForwardToOneRelation(model, relationID)
	if !forward || endpoint.FieldID() != golem.FieldID(entry.FieldID()) || endpoint.Cardinality() != compilerir.RelationOne || len(endpoint.Correlation()) == 0 {
		return false
	}
	for _, pair := range endpoint.Correlation() {
		if !covered[pair.ParentFieldID()] {
			return false
		}
	}
	return true
}

func (app *App[P, A]) deleteSnapshotDeclared(snapshot mutationdecode.Row) bool {
	model, ok := app.registry.Model(golem.ModelID(snapshot.ModelID()))
	if !ok {
		return false
	}
	_, declared, ok := model.EventSchema()
	if !ok {
		return false
	}
	cells := snapshot.Cells()
	if len(cells) != len(declared) {
		return false
	}
	for _, fieldID := range declared {
		if _, present := snapshot.Cell(policyir.FieldID(fieldID)); !present {
			return false
		}
	}
	return true
}

func (app *App[P, A]) observeDeleteCoverage(ctx context.Context, model golem.ModelID, conditions ...policyir.Condition) {
	if app.eventObserver == nil || len(conditions) == 0 {
		return
	}
	metadata, ok := app.registry.Model(model)
	if !ok {
		return
	}
	_, declared, ok := metadata.EventSchema()
	if !ok {
		return
	}
	covered := make(map[golem.FieldID]bool, len(declared))
	for _, fieldID := range declared {
		covered[fieldID] = true
	}
	plan, err := dependency.Collect(conditions...)
	if err != nil {
		return
	}
	var missing []golem.FieldID
	for _, entry := range plan.Dependencies().Entries() {
		fieldID := golem.FieldID(entry.FieldID())
		switch entry.Kind() {
		case dependency.Scalar:
			if !covered[fieldID] {
				missing = append(missing, fieldID)
			}
		case dependency.Relation:
			if !app.deletedRelationCovered(model, entry, covered) {
				missing = append(missing, fieldID)
			}
		}
	}
	if len(missing) == 0 {
		return
	}
	sort.Slice(missing, func(i, j int) bool { return bytes.Compare(missing[i][:], missing[j][:]) < 0 })
	key := append([]byte(nil), model[:]...)
	for _, fieldID := range missing {
		key = append(key, fieldID[:]...)
	}
	if _, reported := app.deleteCoverageReported.LoadOrStore(string(key), struct{}{}); reported {
		return
	}
	events.Observe(app.eventObserver, ctx, model, golem.EventDeleted, events.ObservationDeleteCoverage, events.OutcomeSuccess, "", 0, 0, 0, 0, int64(len(missing)))
}

func eventEvaluateField(cell mutationdecode.Cell) (evaluate.Field, error) {
	if cell.IsNull() {
		return evaluate.NullField(cell.FieldID()), nil
	}
	value, present := cell.PolicyValue()
	if !present {
		return evaluate.Field{}, fmt.Errorf("delete snapshot value is absent")
	}
	if values, list := value.List(); list {
		elements := make([]evaluate.ListElement, len(values))
		for index, item := range values {
			var err error
			elements[index], err = evaluate.ValidListElement(item)
			if err != nil {
				return evaluate.Field{}, err
			}
		}
		return evaluate.ListField(cell.FieldID(), elements...)
	}
	return evaluate.ValueField(cell.FieldID(), value)
}

func snapshotEventPrincipal[P any](principal P, snapshot func(P) (P, error)) (P, error) {
	if snapshot != nil {
		value, err := snapshot(principal)
		if err != nil {
			var zero P
			return zero, events.Failure(events.CodeSubscriptionRevalidation)
		}
		return value, nil
	}
	if err := validateImmutablePrincipal(reflect.ValueOf(principal), "principal"); err != nil {
		var zero P
		return zero, events.Failure(events.CodeSubscriptionRevalidation)
	}
	return principal, nil
}

func validateImmutablePrincipal(value reflect.Value, path string) error {
	return validateImmutableValue(value, path, func(path string, kind reflect.Kind, mutable bool) error {
		if mutable {
			return fmt.Errorf("GOLEM_SUBSCRIPTION_REVALIDATION: %s has mutable or aliasing kind %s; configure SnapshotPrincipal", path, kind)
		}
		return fmt.Errorf("GOLEM_SUBSCRIPTION_REVALIDATION: %s has unsupported kind %s; configure SnapshotPrincipal", path, kind)
	})
}

func (app *App[P, A]) endEventStreams(failure error) {
	app.eventMu.Lock()
	hubs := make([]*subscription.ModelHub[any], 0, len(app.eventHubs))
	for _, hub := range app.eventHubs {
		hubs = append(hubs, hub)
	}
	app.eventMu.Unlock()
	for _, hub := range hubs {
		hub.EndAll(failure)
	}
}
