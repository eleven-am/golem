// Package observe exposes Golem's immutable, bounded, label-only production
// observation stream. Records never contain SQL, bind values, errors, GraphQL
// documents, variables, rows, principals, DSNs, or event payload bytes.
package observe

import (
	"context"
	"regexp"
	"time"

	"github.com/eleven-am/golem/go/golem"
	internalvalue "github.com/eleven-am/golem/go/internal/observation"
)

// Kind names the area of Golem an Observation comes from, such as reads,
// mutations, GraphQL, queue work or events.
type Kind string

// Phase names the step within an operation that an Observation reports, such
// as start, finish, commit or retry.
type Phase string

// Outcome is the result an Observation reports, such as success, failure or
// refused.
type Outcome string

// Reason classifies a non-success Outcome, such as authorization, conflict or
// timeout. ReasonNone is the empty reason.
type Reason string

// Operation names the specific operation an Observation reports, such as
// "queue.execute" or "cdc.receive".
type Operation string

const (
	KindRuntime      Kind = "runtime"
	KindRead         Kind = "read"
	KindMutation     Kind = "mutation"
	KindGraphQL      Kind = "graphql"
	KindAnalytics    Kind = "analytics"
	KindScopedRead   Kind = "scoped_read"
	KindTransaction  Kind = "transaction"
	KindHook         Kind = "hook"
	KindRelationLoad Kind = "relation_load"
	KindMigration    Kind = "migration"
	KindEvent        Kind = "event"
	KindSubscription Kind = "subscription"
	KindCDC          Kind = "cdc"
	KindShutdown     Kind = "shutdown"
	KindSemantic     Kind = "semantic"
	KindQueryPlan    Kind = "query_plan"
	KindQueue        Kind = "queue"
)

const (
	PhaseStart       Phase = "start"
	PhaseFinish      Phase = "finish"
	PhaseAttempt     Phase = "attempt"
	PhaseRetry       Phase = "retry"
	PhaseCommit      Phase = "commit"
	PhaseRollback    Phase = "rollback"
	PhaseBefore      Phase = "before"
	PhaseAfter       Phase = "after"
	PhaseAfterCommit Phase = "after_commit"
	PhaseClaim       Phase = "claim"
	PhaseAcknowledge Phase = "acknowledge"
	PhaseDeliver     Phase = "deliver"
	PhaseSuppress    Phase = "suppress"
	PhaseOverflow    Phase = "overflow"
	PhaseCancel      Phase = "cancel"
	PhaseOpen        Phase = "open"
	PhaseClose       Phase = "close"
	PhaseVerify      Phase = "verify"
	PhaseApply       Phase = "apply"
)

const (
	OutcomeSuccess    Outcome = "success"
	OutcomeFailure    Outcome = "failure"
	OutcomeRefused    Outcome = "refused"
	OutcomeCancelled  Outcome = "cancelled"
	OutcomeSuppressed Outcome = "suppressed"
	OutcomeRetrying   Outcome = "retrying"
	OutcomeOverflow   Outcome = "overflow"
)

const (
	ReasonNone                   Reason = ""
	ReasonAuthorization          Reason = "authorization"
	ReasonInvalidInput           Reason = "invalid_input"
	ReasonNotFound               Reason = "not_found"
	ReasonConflict               Reason = "conflict"
	ReasonProvider               Reason = "provider"
	ReasonCapability             Reason = "capability"
	ReasonSchemaDrift            Reason = "schema_drift"
	ReasonMigrationHistory       Reason = "migration_history"
	ReasonLimit                  Reason = "limit"
	ReasonTimeout                Reason = "timeout"
	ReasonPanic                  Reason = "panic"
	ReasonTransport              Reason = "transport"
	ReasonQueueFull              Reason = "queue_full"
	ReasonRevalidation           Reason = "revalidation"
	ReasonFiltered               Reason = "filtered"
	ReasonDeletionUnverifiable   Reason = "deletion_unverifiable"
	ReasonEntityAbsent           Reason = "entity_absent"
	ReasonCorrelatedGolemWrite   Reason = "correlated_golem_write"
	ReasonCDCSuperseded          Reason = "cdc_superseded"
	ReasonIncompatibleGeneration Reason = "incompatible_generation"
	ReasonClosed                 Reason = "closed"
)

const (
	OperationRuntimeOpen                 Operation = "runtime.open"
	OperationRuntimeMaintenance          Operation = "runtime.maintenance"
	OperationReadFindUnique              Operation = "read.find_unique"
	OperationReadFindFirst               Operation = "read.find_first"
	OperationReadFindMany                Operation = "read.find_many"
	OperationReadCount                   Operation = "read.count"
	OperationMutationCreate              Operation = "mutation.create"
	OperationMutationUpdate              Operation = "mutation.update"
	OperationMutationUpsert              Operation = "mutation.upsert"
	OperationMutationDelete              Operation = "mutation.delete"
	OperationMutationUpdateMany          Operation = "mutation.update_many"
	OperationMutationDeleteMany          Operation = "mutation.delete_many"
	OperationMutationConnect             Operation = "mutation.connect"
	OperationMutationDisconnect          Operation = "mutation.disconnect"
	OperationMutationSetRelation         Operation = "mutation.set_relation"
	OperationMutationCustom              Operation = "mutation.custom"
	OperationMutationOperation           Operation = "mutation.operation"
	OperationGraphQLRequest              Operation = "graphql.request"
	OperationGraphQLQuery                Operation = "graphql.query"
	OperationGraphQLMutation             Operation = "graphql.mutation"
	OperationGraphQLSubscription         Operation = "graphql.subscription"
	OperationGraphQLCustomQuery          Operation = "graphql.custom_query"
	OperationGraphQLCustomMutation       Operation = "graphql.custom_mutation"
	OperationGraphQLComputed             Operation = "graphql.computed"
	OperationGraphQLBatchedComputed      Operation = "graphql.batched_computed"
	OperationAnalyticsAggregate          Operation = "analytics.aggregate"
	OperationAnalyticsGroupBy            Operation = "analytics.group_by"
	OperationAnalyticsRelationGroupBy    Operation = "analytics.relation_group_by"
	OperationScopedRead                  Operation = "scoped.read"
	OperationCallerTransaction           Operation = "transaction.caller"
	OperationSystemTransaction           Operation = "transaction.system"
	OperationSystemEscape                Operation = "transaction.system_escape"
	OperationHookFindOne                 Operation = "hook.find_one"
	OperationHookFindFirst               Operation = "hook.find_first"
	OperationHookFindMany                Operation = "hook.find_many"
	OperationHookCreate                  Operation = "hook.create"
	OperationHookUpdate                  Operation = "hook.update"
	OperationHookDelete                  Operation = "hook.delete"
	OperationHookUpdateMany              Operation = "hook.update_many"
	OperationHookDeleteMany              Operation = "hook.delete_many"
	OperationRelationLoad                Operation = "relation.load"
	OperationEventPublisherClaim         Operation = "event.publisher_claim"
	OperationEventPublisherAttempt       Operation = "event.publisher_attempt"
	OperationEventPublisherAcknowledge   Operation = "event.publisher_acknowledge"
	OperationEventPublisherRetry         Operation = "event.publisher_retry"
	OperationEventPublisherBlock         Operation = "event.publisher_block"
	OperationEventDepthPending           Operation = "event.depth_pending"
	OperationEventDepthBlocked           Operation = "event.depth_blocked"
	OperationEventDepthRetired           Operation = "event.depth_retired"
	OperationEventRetention              Operation = "event.retention"
	OperationEventTransportReceive       Operation = "event.transport_receive"
	OperationEventTransportReconnect     Operation = "event.transport_reconnect"
	OperationEventTopology               Operation = "event.topology"
	OperationSubscriptionMembership      Operation = "subscription.membership"
	OperationSubscriptionEvaluation      Operation = "subscription.evaluation"
	OperationSubscriptionDelivery        Operation = "subscription.delivery"
	OperationSubscriptionSuppression     Operation = "subscription.suppression"
	OperationSubscriptionOverflow        Operation = "subscription.overflow"
	OperationSubscriptionCancellation    Operation = "subscription.cancellation"
	OperationSubscriptionDeleteCoverage  Operation = "subscription.delete_coverage"
	OperationEventDeleteSnapshotOversize Operation = "event.delete_snapshot_oversize"
	OperationCDCReceive                  Operation = "cdc.receive"
	OperationCDCAcknowledge              Operation = "cdc.acknowledge"
	OperationMigrationInspect            Operation = "migration.inspect"
	OperationShutdownHTTP                Operation = "shutdown.http"
	OperationShutdownPublisher           Operation = "shutdown.publisher"
	OperationSemanticRefresh             Operation = "semantic.refresh"
	OperationSemanticProvider            Operation = "semantic.provider"
	OperationSemanticRank                Operation = "semantic.rank"
	OperationSemanticVectors             Operation = "semantic.vectors"
	OperationQueryPlanExplain            Operation = "query_plan.explain"
	OperationQueueExecute                Operation = "queue.execute"
)

// Observation is immutable and can only be produced through Golem's validated
// runtime bridge.
type Observation struct{ value internalvalue.Value }

// Kind returns the area of Golem the observation comes from.
func (value Observation) Kind() Kind { return Kind(value.value.KindValue) }

// Phase returns the step the observation reports.
func (value Observation) Phase() Phase { return Phase(value.value.PhaseValue) }

// Outcome returns the result of the observed step.
func (value Observation) Outcome() Outcome { return Outcome(value.value.OutcomeValue) }

// Reason returns why the step did not succeed, or ReasonNone.
func (value Observation) Reason() Reason { return Reason(value.value.ReasonValue) }

// Provider returns the database provider, or the empty provider when none
// applies.
func (value Observation) Provider() golem.Provider { return value.value.ProviderValue }

// ModelID returns the model the observation concerns, or the zero ID.
func (value Observation) ModelID() golem.ModelID { return value.value.ModelIDValue }

// Operation returns the observed operation.
func (value Observation) Operation() Operation { return Operation(value.value.OperationValue) }

// Duration returns how long the observed step took, or zero.
func (value Observation) Duration() time.Duration { return value.value.DurationValue }

// StatementCount returns the number of SQL statements the step ran.
func (value Observation) StatementCount() int { return value.value.StatementCountValue }

// Attempt returns the attempt number, or zero when the step is not retried.
func (value Observation) Attempt() int { return value.value.AttemptValue }

// QueueDepth returns the observed queue's length, or zero.
func (value Observation) QueueDepth() int { return value.value.QueueDepthValue }

// QueueLimit returns the observed queue's limit, or zero. When non-zero it is
// at least QueueDepth.
func (value Observation) QueueLimit() int { return value.value.QueueLimitValue }

// AggregateCount returns the number of items the observation stands for, such
// as rows or events.
func (value Observation) AggregateCount() int64 { return value.value.AggregateCountValue }

// QueueType returns the job type name for a KindQueue observation, and the
// empty string otherwise.
func (value Observation) QueueType() string { return value.value.QueueTypeValue }

// Observer receives Golem's observations. Set it as the application Config's
// Observer. ObserveGolem is called synchronously on Golem's own goroutines,
// possibly many at once, with a context that has a 100ms deadline; a panic in
// it is recovered and ignored. Return quickly, or wrap a slow observer with
// NewDispatcher. The observe/slog and observe/otel adapters already queue.
type Observer interface {
	ObserveGolem(context.Context, Observation)
}

const observationDeadline = 100 * time.Millisecond

const maximumObservationCount = int64(^uint32(0) >> 1)

var canonicalQueueType = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

func init() {
	internalvalue.RegisterEmitter(func(candidate any, value internalvalue.Value) {
		observer, ok := candidate.(Observer)
		if !ok || observer == nil || !valid(value) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), observationDeadline)
		defer cancel()
		observation := Observation{value: value}
		func() {
			defer func() { _ = recover() }()
			observer.ObserveGolem(ctx, observation)
		}()
	})
}

func valid(value internalvalue.Value) bool {
	if !validKind(Kind(value.KindValue)) || !validPhase(Phase(value.PhaseValue)) ||
		!validOutcome(Outcome(value.OutcomeValue)) || !validReason(Reason(value.ReasonValue)) ||
		!validOperation(Operation(value.OperationValue)) ||
		(value.ProviderValue != "" && value.ProviderValue != golem.SQLite && value.ProviderValue != golem.PostgreSQL) ||
		value.DurationValue < 0 ||
		value.StatementCountValue < 0 || int64(value.StatementCountValue) > maximumObservationCount ||
		value.AttemptValue < 0 || int64(value.AttemptValue) > maximumObservationCount ||
		value.QueueDepthValue < 0 || int64(value.QueueDepthValue) > maximumObservationCount ||
		value.QueueLimitValue < 0 || int64(value.QueueLimitValue) > maximumObservationCount ||
		value.AggregateCountValue < 0 || value.AggregateCountValue > maximumObservationCount {
		return false
	}
	if Kind(value.KindValue) == KindQueue {
		if Operation(value.OperationValue) != OperationQueueExecute || !canonicalQueueType.MatchString(value.QueueTypeValue) {
			return false
		}
	} else if Operation(value.OperationValue) == OperationQueueExecute || value.QueueTypeValue != "" {
		return false
	}
	return value.QueueLimitValue == 0 || value.QueueDepthValue <= value.QueueLimitValue
}

func validKind(value Kind) bool {
	switch value {
	case KindRuntime, KindRead, KindMutation, KindGraphQL, KindAnalytics, KindScopedRead,
		KindTransaction, KindHook, KindRelationLoad, KindMigration, KindEvent,
		KindSubscription, KindCDC, KindShutdown, KindSemantic, KindQueryPlan, KindQueue:
		return true
	default:
		return false
	}
}

func validPhase(value Phase) bool {
	switch value {
	case PhaseStart, PhaseFinish, PhaseAttempt, PhaseRetry, PhaseCommit, PhaseRollback,
		PhaseBefore, PhaseAfter, PhaseAfterCommit, PhaseClaim, PhaseAcknowledge,
		PhaseDeliver, PhaseSuppress, PhaseOverflow, PhaseCancel, PhaseOpen, PhaseClose,
		PhaseVerify, PhaseApply:
		return true
	default:
		return false
	}
}

func validOutcome(value Outcome) bool {
	switch value {
	case OutcomeSuccess, OutcomeFailure, OutcomeRefused, OutcomeCancelled,
		OutcomeSuppressed, OutcomeRetrying, OutcomeOverflow:
		return true
	default:
		return false
	}
}

func validReason(value Reason) bool {
	switch value {
	case ReasonNone, ReasonAuthorization, ReasonInvalidInput, ReasonNotFound, ReasonConflict,
		ReasonProvider, ReasonCapability, ReasonSchemaDrift, ReasonMigrationHistory, ReasonLimit,
		ReasonTimeout, ReasonPanic, ReasonTransport, ReasonQueueFull, ReasonRevalidation,
		ReasonFiltered, ReasonDeletionUnverifiable, ReasonEntityAbsent, ReasonCorrelatedGolemWrite, ReasonCDCSuperseded,
		ReasonIncompatibleGeneration, ReasonClosed:
		return true
	default:
		return false
	}
}

func validOperation(value Operation) bool {
	switch value {
	case OperationRuntimeOpen, OperationRuntimeMaintenance, OperationReadFindUnique, OperationReadFindFirst, OperationReadFindMany,
		OperationReadCount, OperationMutationCreate, OperationMutationUpdate, OperationMutationUpsert,
		OperationMutationDelete, OperationMutationUpdateMany, OperationMutationDeleteMany,
		OperationMutationConnect, OperationMutationDisconnect, OperationMutationSetRelation, OperationMutationCustom,
		OperationMutationOperation, OperationGraphQLRequest, OperationGraphQLQuery, OperationGraphQLMutation, OperationGraphQLSubscription,
		OperationGraphQLCustomQuery, OperationGraphQLCustomMutation, OperationGraphQLComputed,
		OperationGraphQLBatchedComputed, OperationAnalyticsAggregate, OperationAnalyticsGroupBy,
		OperationAnalyticsRelationGroupBy, OperationScopedRead, OperationCallerTransaction,
		OperationSystemTransaction, OperationSystemEscape, OperationHookFindOne, OperationHookFindFirst, OperationHookFindMany,
		OperationHookCreate, OperationHookUpdate, OperationHookDelete,
		OperationHookUpdateMany, OperationHookDeleteMany, OperationRelationLoad,
		OperationEventPublisherClaim, OperationEventPublisherAttempt, OperationEventPublisherAcknowledge,
		OperationEventPublisherRetry, OperationEventPublisherBlock, OperationEventRetention,
		OperationEventDepthPending, OperationEventDepthBlocked, OperationEventDepthRetired,
		OperationEventTransportReceive, OperationEventTransportReconnect, OperationEventTopology, OperationSubscriptionMembership,
		OperationSubscriptionEvaluation, OperationSubscriptionDelivery, OperationSubscriptionSuppression,
		OperationSubscriptionOverflow, OperationSubscriptionCancellation, OperationCDCReceive,
		OperationSubscriptionDeleteCoverage, OperationEventDeleteSnapshotOversize,
		OperationCDCAcknowledge, OperationMigrationInspect, OperationShutdownHTTP,
		OperationShutdownPublisher, OperationSemanticRefresh, OperationSemanticProvider,
		OperationSemanticRank, OperationSemanticVectors, OperationQueryPlanExplain, OperationQueueExecute:
		return true
	default:
		return false
	}
}
