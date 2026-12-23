package golem

import (
	"context"
	"fmt"
	"time"

	"github.com/eleven-am/golem/go/internal/event/metadatavalue"
)

// EventAction is the closed action vocabulary shared by durable mutation
// facts, typed event streams, transports, and GraphQL subscriptions.
type EventAction string

const (
	EventCreated EventAction = "created"
	EventUpdated EventAction = "updated"
	EventDeleted EventAction = "deleted"
	EventExited  EventAction = "exited"
)

// EventID is the unique ID of one recorded event.
type EventID [16]byte

// CausationID identifies the transaction that recorded an event. Every event
// recorded by one transaction carries the same CausationID.
type CausationID [16]byte

// EventSchemaDigest is the fixed-width digest of one model's generated event
// payload schema.
type EventSchemaDigest [32]byte

// EventMetadata is the immutable public portion of a validated event. Its
// representation is private so application code cannot forge deliverable
// event metadata from model IDs or transport bytes.
type EventMetadata struct {
	eventID     EventID
	action      EventAction
	causationID CausationID
	ordinal     uint32
	recordedAt  time.Time
	generation  SchemaDigest
	eventSchema EventSchemaDigest
	hasSchema   bool
	model       ModelID
	version     int64
}

// RuntimeValidatedEventMetadata consumes a representation-closed internal
// capability. The argument type lives below Go's internal-package boundary, so
// an external application can inspect EventMetadata but cannot implement a
// lookalike view and materialize arbitrary metadata.
func RuntimeValidatedEventMetadata(value metadatavalue.Value) (EventMetadata, error) {
	eventID, action := EventID(value.EventID()), EventAction(value.Action())
	causation, ordinal := CausationID(value.CausationID()), value.Ordinal()
	recordedAt, generation, model := value.RecordedAt(), SchemaDigest(value.Generation()), ModelID(value.ModelID())
	eventSchemaValue, hasSchema := value.EventSchema()
	eventSchema := EventSchemaDigest(eventSchemaValue)
	if eventID == (EventID{}) || causation == (CausationID{}) || ordinal == 0 || recordedAt.IsZero() || generation == (SchemaDigest{}) || model == (ModelID{}) {
		return EventMetadata{}, fmt.Errorf("GOLEM_EVENT_CODEC: validated metadata is incomplete")
	}
	if action != EventCreated && action != EventUpdated && action != EventDeleted && action != EventExited {
		return EventMetadata{}, fmt.Errorf("GOLEM_EVENT_CODEC: validated metadata action is unknown")
	}
	version := value.Version()
	if version < 0 {
		return EventMetadata{}, fmt.Errorf("GOLEM_EVENT_CODEC: validated metadata carries no row version")
	}
	recordedAt = recordedAt.UTC().Truncate(time.Microsecond)
	if hasSchema && eventSchema == (EventSchemaDigest{}) || !hasSchema && eventSchema != (EventSchemaDigest{}) {
		return EventMetadata{}, fmt.Errorf("GOLEM_EVENT_CODEC: validated event-schema metadata is inconsistent")
	}
	return EventMetadata{eventID: eventID, action: action, causationID: causation, ordinal: ordinal, recordedAt: recordedAt, generation: generation, eventSchema: eventSchema, hasSchema: hasSchema, model: model, version: version}, nil
}

// EventID returns the event's unique ID.
func (metadata EventMetadata) EventID() EventID { return metadata.eventID }

// Action returns whether the row was created, updated, deleted, or left the
// stream.
func (metadata EventMetadata) Action() EventAction { return metadata.action }

// CausationID returns the ID shared by every event of the transaction that
// recorded this event.
func (metadata EventMetadata) CausationID() CausationID { return metadata.causationID }

// TransactionOrdinal returns the event's position within its transaction. It
// is always greater than zero.
func (metadata EventMetadata) TransactionOrdinal() uint32 { return metadata.ordinal }

// RecordedAt returns when the event was recorded, in UTC with microsecond
// precision.
func (metadata EventMetadata) RecordedAt() time.Time { return metadata.recordedAt }

// GenerationDigest returns the schema generation digest the event was
// recorded under.
func (metadata EventMetadata) GenerationDigest() SchemaDigest { return metadata.generation }

// ModelID returns the model of the changed row.
func (metadata EventMetadata) ModelID() ModelID { return metadata.model }

// Version returns the row version the event reports. It is never negative.
func (metadata EventMetadata) Version() int64 { return metadata.version }

// EventSchemaDigest returns the event payload schema digest the event was
// recorded with, and false when the event carries none.
func (metadata EventMetadata) EventSchemaDigest() (EventSchemaDigest, bool) {
	return metadata.eventSchema, metadata.hasSchema
}

// EventOption is sealed to Golem's typed where and selection constructors.
// Values retain their model witness and own mutable input data at freeze time.
type EventOption[M any] interface{ eventOption(M) eventOptionNode[M] }

type eventOptionKind uint8

const (
	eventOptionWhere eventOptionKind = iota + 1
	eventOptionSelect
	eventOptionRecheck
	eventOptionReadAfterReady
)

type eventOptionNode[M any] struct {
	kind      eventOptionKind
	predicate Predicate[M]
	fields    []FieldID
	interval  time.Duration
	check     func(context.Context) error
}

type eventOption[M any] struct{ node eventOptionNode[M] }

func (option eventOption[M]) eventOption(M) eventOptionNode[M] {
	result := option.node
	result.fields = append([]FieldID(nil), option.node.fields...)
	return result
}

// EventWhere returns an event option that delivers only events whose row
// matches predicate. It may be given once per stream, and its conditions may
// refer only to the model's stored fields and relations; otherwise opening the
// stream fails with a GOLEM_SUBSCRIPTION_INVALID error.
func EventWhere[M any](predicate Predicate[M]) EventOption[M] {
	return eventOption[M]{node: eventOptionNode[M]{kind: eventOptionWhere, predicate: predicate}}
}

// EventSelect returns an event option that selects the fields read into the
// Entity of each created or updated event. Without it, events carry no entity.
// It may be given once per stream and must name at least one field, without
// repeats, that is a stored field or relation of the model; otherwise opening
// the stream fails with a GOLEM_SUBSCRIPTION_INVALID error.
func EventSelect[M any](fields ...Field[M]) EventOption[M] {
	identities := make([]FieldID, len(fields))
	var witness M
	for index, field := range fields {
		if field != nil {
			field.fieldModel(witness)
			identities[index] = field.fieldIdentity()
		}
	}
	return eventOption[M]{node: eventOptionNode[M]{kind: eventOptionSelect, fields: identities}}
}

const minimumEventRecheckInterval = time.Second

// EventRecheck returns an event option that runs check every interval while
// the stream is open, for revocation the policy cannot see. check must not be
// nil and interval must be at least one second; the option may be given once
// per stream. An error from check ends the stream with FORBIDDEN, unless it is
// an events error carrying REVALIDATION, RESYNC or SOURCE_CLOSED, which is
// passed on. A panic in check ends the stream with SOURCE_CLOSED.
func EventRecheck[M any](interval time.Duration, check func(context.Context) error) EventOption[M] {
	return eventOption[M]{node: eventOptionNode[M]{kind: eventOptionRecheck, interval: interval, check: check}}
}

// EventReadAfterReady returns an event option stating that the caller reads
// its baseline state from the database after Events returns and applies later
// events to that view. With EventDependencyEvidence enabled and a
// process-local transport, golem can then suppress a delayed dependency resync
// for a commit it proves was visible when the stream was admitted. It may be
// given once per stream.
func EventReadAfterReady[M any]() EventOption[M] {
	return eventOption[M]{node: eventOptionNode[M]{kind: eventOptionReadAfterReady}}
}

// FrozenEventRequest is the validated, owned form of a stream's event options,
// produced by RuntimeFreezeEventOptions. It exposes no transport or publisher
// capability.
type FrozenEventRequest struct {
	model          ModelID
	where          *FrozenPredicate
	selection      []FieldID
	interval       time.Duration
	recheck        func(context.Context) error
	readAfterReady bool
}

// RuntimeFreezeEventOptions validates options against descriptor and returns
// the frozen request, failing with a GOLEM_SUBSCRIPTION_INVALID error on a nil,
// repeated, or invalid option. It is called by the golem runtime; applications
// do not call it directly.
func RuntimeFreezeEventOptions[M any](descriptor ModelDescriptor[M], options ...EventOption[M]) (FrozenEventRequest, error) {
	metadata := descriptor.Metadata()
	model := metadata.ModelID()
	if model == (ModelID{}) {
		return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: model descriptor is absent")
	}
	storedFields := make(map[FieldID]struct{}, len(metadata.ScanFields()))
	for _, field := range metadata.ScanFields() {
		if field != (FieldID{}) {
			storedFields[field] = struct{}{}
		}
	}
	relations := make(map[FieldID]RelationID, len(metadata.Relations()))
	for _, relation := range metadata.Relations() {
		if relation.ModelID() == model && relation.FieldID() != (FieldID{}) && relation.RelationID() != (RelationID{}) {
			relations[relation.FieldID()] = relation.RelationID()
		}
	}
	result := FrozenEventRequest{model: model}
	var witness M
	for index, option := range options {
		if option == nil {
			return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: option %d is nil", index)
		}
		node := option.eventOption(witness)
		switch node.kind {
		case eventOptionWhere:
			if result.where != nil {
				return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: where is declared more than once")
			}
			frozen, err := node.predicate.Freeze(descriptor)
			if err != nil {
				return FrozenEventRequest{}, err
			}
			if err := validateEventPredicateRoot(frozen.View().Root(), storedFields, relations); err != nil {
				return FrozenEventRequest{}, err
			}
			result.where = &frozen
		case eventOptionSelect:
			if result.selection != nil {
				return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: selection is declared more than once")
			}
			if len(node.fields) == 0 {
				return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: selection is empty")
			}
			seen := make(map[FieldID]bool, len(node.fields))
			for fieldIndex, field := range node.fields {
				if field == (FieldID{}) || seen[field] {
					return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: selection field %d is absent or duplicated", fieldIndex)
				}
				if _, stored := storedFields[field]; !stored {
					if _, relation := relations[field]; !relation {
						return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: selection field %d is foreign to the model descriptor", fieldIndex)
					}
				}
				seen[field] = true
			}
			result.selection = append([]FieldID(nil), node.fields...)
		case eventOptionRecheck:
			if result.recheck != nil {
				return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: recheck is declared more than once")
			}
			if node.check == nil || node.interval < minimumEventRecheckInterval {
				return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: recheck requires a check and an interval of at least %s, got %s", minimumEventRecheckInterval, node.interval)
			}
			result.interval, result.recheck = node.interval, node.check
		case eventOptionReadAfterReady:
			if result.readAfterReady {
				return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: read-after-ready is declared more than once")
			}
			result.readAfterReady = true
		default:
			return FrozenEventRequest{}, fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: option %d has an unknown kind", index)
		}
	}
	return result, nil
}

func validateEventPredicateRoot(condition FrozenConditionView, storedFields map[FieldID]struct{}, relations map[FieldID]RelationID) error {
	switch condition.Kind() {
	case FrozenConditionConstant:
		return nil
	case FrozenConditionLogical:
		for _, child := range condition.Children() {
			if err := validateEventPredicateRoot(child, storedFields, relations); err != nil {
				return err
			}
		}
		return nil
	case FrozenConditionRelation:
		reference, ok := condition.Relation()
		if !ok || relations[reference.FieldID()] != reference.RelationID() {
			return fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: where contains a foreign relation")
		}
		// A ModelDescriptor deliberately contains only this model's shape. The
		// complete runtime registry validates fields below the relation edge.
		return nil
	case FrozenConditionScalar, FrozenConditionList, FrozenConditionJSON:
		field, ok := condition.FieldID()
		if !ok {
			return fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: where contains an absent field")
		}
		if _, stored := storedFields[field]; !stored {
			return fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: where contains a foreign field")
		}
		return nil
	default:
		return fmt.Errorf("GOLEM_SUBSCRIPTION_INVALID: where contains an unknown condition")
	}
}

// ModelID returns the subscribed model.
func (request FrozenEventRequest) ModelID() ModelID { return request.model }

// ReadAfterReady reports whether EventReadAfterReady was given.
func (request FrozenEventRequest) ReadAfterReady() bool { return request.readAfterReady }

// Where returns a copy of the stream filter, and false when none was given.
func (request FrozenEventRequest) Where() (FrozenPredicate, bool) {
	if request.where == nil {
		return FrozenPredicate{}, false
	}
	return cloneFrozenPredicate(*request.where), true
}

// Selection returns a copy of the selected fields, or nil when no selection
// was given.
func (request FrozenEventRequest) Selection() []FieldID {
	return append([]FieldID(nil), request.selection...)
}

// Recheck returns the recheck interval and check, and false when no
// EventRecheck was given.
func (request FrozenEventRequest) Recheck() (time.Duration, func(context.Context) error, bool) {
	return request.interval, request.recheck, request.recheck != nil
}

// EventStream delivers one subscriber's change events in order. It never skips
// an event silently. Subscribing returns only once the transport subscription
// is live, retrying a transient connect failure until then, so the stream
// covers every event published after it returns. When the transport drops or
// fails mid-stream, Recv ends the stream with GOLEM_SUBSCRIPTION_RESYNC instead
// of reconnecting behind the caller's back, because the events it missed cannot
// be replayed. On that code the caller refetches the state it derives from
// events and subscribes again. A caller that falls behind its queue ends with
// GOLEM_SUBSCRIPTION_OVERFLOW and recovers the same way.
type EventStream[E any] interface {
	Recv(context.Context) (E, error)
	Close() error
}

// EventModelMetadata is the immutable generated registry entry used to route a
// validated notice to its exact generated identity and event payload shape.
type EventModelMetadata struct {
	model        ModelID
	schema       EventSchemaDigest
	identity     []FieldID
	payloadType  string
	identityType string
}

// GeneratedEventModelMetadata builds the event registry entry for one model
// from its ID, event schema digest, identity fields, and generated payload and
// identity type names. It is called by generated code; applications do not call it directly.
func GeneratedEventModelMetadata(model ModelID, schema EventSchemaDigest, identity []FieldID, payloadType, identityType string) EventModelMetadata {
	return EventModelMetadata{model: model, schema: schema, identity: append([]FieldID(nil), identity...), payloadType: payloadType, identityType: identityType}
}

// ModelID returns the model ID.
func (metadata EventModelMetadata) ModelID() ModelID { return metadata.model }

// EventSchemaDigest returns the model's event payload schema digest.
func (metadata EventModelMetadata) EventSchemaDigest() EventSchemaDigest { return metadata.schema }

// IdentityFields returns a copy of the fields that form the event identity.
func (metadata EventModelMetadata) IdentityFields() []FieldID {
	return append([]FieldID(nil), metadata.identity...)
}

// PayloadTypeName returns the name of the generated event type, such as
// NoteEvent.
func (metadata EventModelMetadata) PayloadTypeName() string { return metadata.payloadType }

// IdentityTypeName returns the name of the generated event identity type,
// such as NoteEventIdentity.
func (metadata EventModelMetadata) IdentityTypeName() string { return metadata.identityType }

func (metadata EventModelMetadata) clone() EventModelMetadata {
	return GeneratedEventModelMetadata(metadata.model, metadata.schema, metadata.identity, metadata.payloadType, metadata.identityType)
}

// PackageEventRegistry lists the event metadata of one generated package,
// stamped with the package's generation digest.
type PackageEventRegistry struct {
	generation SchemaDigest
	models     []EventModelMetadata
}

// EventRegistry is the application's event metadata across every generated
// package. It is built by GeneratedEventRegistry and supplied to the runtime
// configuration.
type EventRegistry struct {
	generation SchemaDigest
	packages   []PackageEventRegistry
}

// GeneratedPackageEventRegistry builds one package's event registry from its
// generation digest and a copy of each model entry. It is called by generated
// code; applications do not call it directly.
func GeneratedPackageEventRegistry(generation SchemaDigest, models ...EventModelMetadata) PackageEventRegistry {
	result := PackageEventRegistry{generation: generation, models: make([]EventModelMetadata, len(models))}
	for index, model := range models {
		result.models[index] = model.clone()
	}
	return result
}

// GeneratedEventRegistry combines package registries into the application
// registry, returning a *GenerationDigestError when expected is zero or a
// package carries another digest, and an error when a model repeats or has
// incomplete metadata. It is called by generated code; applications do not call it directly.
func GeneratedEventRegistry(expected SchemaDigest, packages ...PackageEventRegistry) (EventRegistry, error) {
	digests := make([]SchemaDigest, len(packages))
	for index, registry := range packages {
		digests[index] = registry.generation
	}
	if err := validateGenerationDigests("events", expected, digests); err != nil {
		return EventRegistry{}, err
	}
	seen := make(map[ModelID]bool)
	result := EventRegistry{generation: expected, packages: make([]PackageEventRegistry, len(packages))}
	for index, registry := range packages {
		models := registry.Models()
		for _, model := range models {
			if err := validateEventModelMetadata(model); err != nil {
				return EventRegistry{}, err
			}
			if seen[model.model] {
				return EventRegistry{}, fmt.Errorf("generated event registry repeats model %x", model.model)
			}
			seen[model.model] = true
		}
		result.packages[index] = GeneratedPackageEventRegistry(registry.generation, models...)
	}
	return result, nil
}

func validateEventModelMetadata(metadata EventModelMetadata) error {
	if metadata.model == (ModelID{}) || metadata.schema == (EventSchemaDigest{}) || metadata.payloadType == "" || len(metadata.identity) == 0 {
		return fmt.Errorf("generated event registry contains incomplete model metadata")
	}
	seen := make(map[FieldID]bool, len(metadata.identity))
	for _, field := range metadata.identity {
		if field == (FieldID{}) || seen[field] {
			return fmt.Errorf("generated event registry contains invalid identity fields")
		}
		seen[field] = true
	}
	return nil
}

// GenerationDigest returns the package's generation digest.
func (registry PackageEventRegistry) GenerationDigest() SchemaDigest { return registry.generation }

// Models returns copies of the package's model entries.
func (registry PackageEventRegistry) Models() []EventModelMetadata {
	result := make([]EventModelMetadata, len(registry.models))
	for index, model := range registry.models {
		result[index] = model.clone()
	}
	return result
}

// GenerationDigest returns the application's generation digest.
func (registry EventRegistry) GenerationDigest() SchemaDigest { return registry.generation }

// Models returns copies of every model entry, in package order.
func (registry EventRegistry) Models() []EventModelMetadata {
	var result []EventModelMetadata
	for _, pkg := range registry.packages {
		result = append(result, pkg.Models()...)
	}
	return result
}

// Lookup returns the entry for model, and false when model has no events.
func (registry EventRegistry) Lookup(model ModelID) (EventModelMetadata, bool) {
	for _, metadata := range registry.Models() {
		if metadata.model == model {
			return metadata, true
		}
	}
	return EventModelMetadata{}, false
}
