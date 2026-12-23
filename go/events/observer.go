package events

import (
	"context"
	"time"

	"github.com/eleven-am/golem/go/golem"
	internalvalue "github.com/eleven-am/golem/go/internal/event/value"
)

// ObservationKind names the event-pipeline stage an Observation reports, such
// as a publisher attempt, a subscriber delivery or a suppressed event.
type ObservationKind string

// Outcome is the result an Observation reports: success, failure, suppressed
// or cancelled.
type Outcome string

// SuppressionReason says why an event was not delivered to a subscriber or not
// recorded, on an Observation whose Outcome is OutcomeSuppressed. It is empty
// otherwise.
type SuppressionReason string

const (
	ObservationPublisherClaim         ObservationKind = "publisher_claim"
	ObservationPublisherAttempt       ObservationKind = "publisher_attempt"
	ObservationPublisherAck           ObservationKind = "publisher_ack"
	ObservationPublisherRetry         ObservationKind = "publisher_retry"
	ObservationPublisherBlock         ObservationKind = "publisher_block"
	ObservationDepthPending           ObservationKind = "depth_pending"
	ObservationDepthBlocked           ObservationKind = "depth_blocked"
	ObservationDepthRetired           ObservationKind = "depth_retired"
	ObservationRetention              ObservationKind = "retention"
	ObservationTransportReceive       ObservationKind = "transport_receive"
	ObservationTransportReconnect     ObservationKind = "transport_reconnect"
	ObservationHubMembership          ObservationKind = "hub_membership"
	ObservationEvaluation             ObservationKind = "evaluation"
	ObservationDelivery               ObservationKind = "delivery"
	ObservationSuppression            ObservationKind = "suppression"
	ObservationOverflow               ObservationKind = "overflow"
	ObservationCancellation           ObservationKind = "cancellation"
	ObservationCDCReceive             ObservationKind = "cdc_receive"
	ObservationCDCAck                 ObservationKind = "cdc_ack"
	ObservationLifecycleFailure       ObservationKind = "lifecycle_failure"
	ObservationDeleteCoverage         ObservationKind = "delete_coverage"
	ObservationDeleteSnapshotOversize ObservationKind = "delete_snapshot_oversize"
	ObservationTopology               ObservationKind = "topology"
)

const (
	OutcomeSuccess    Outcome = "success"
	OutcomeFailure    Outcome = "failure"
	OutcomeSuppressed Outcome = "suppressed"
	OutcomeCancelled  Outcome = "cancelled"
)

const (
	SuppressionFiltered             SuppressionReason = "filtered"
	SuppressionUnauthorized         SuppressionReason = "unauthorized"
	SuppressionDeletionUnverifiable SuppressionReason = "deletion-unverifiable"
	SuppressionEntityAbsent         SuppressionReason = "entity_absent"
	SuppressionDeleteFiltered       SuppressionReason = "delete_filtered"
	SuppressionCorrelatedGolemWrite SuppressionReason = "correlated_golem_write"
	SuppressionDeleteOverDelivered  SuppressionReason = "delete_over_delivered"
	SuppressionCDCSuperseded        SuppressionReason = "cdc_superseded"
)

// Observation is one label-only telemetry record from the event pipeline,
// passed to Observer.ObserveEvent. It holds no event contents, row identities or
// principals. Fields that do not apply to its kind are zero.
type Observation struct{ value internalvalue.Observation }

// ModelID returns the model the observation concerns, or the zero ID.
func (observation Observation) ModelID() golem.ModelID { return observation.value.ModelID() }

// Action returns the event action, or the empty action.
func (observation Observation) Action() golem.EventAction { return observation.value.Action() }

// Kind returns the stage the observation reports.
func (observation Observation) Kind() ObservationKind {
	return ObservationKind(observation.value.Kind())
}

// Outcome returns the result of the observed step.
func (observation Observation) Outcome() Outcome { return Outcome(observation.value.Outcome()) }

// SuppressionReason returns why the event was suppressed, or the empty reason.
func (observation Observation) SuppressionReason() SuppressionReason {
	return SuppressionReason(observation.value.SuppressionReason())
}

// Attempt returns the publisher's attempt count for the causation, or zero.
func (observation Observation) Attempt() int { return observation.value.Attempt() }

// QueueDepth returns the observed queue's length, or zero.
func (observation Observation) QueueDepth() int { return observation.value.QueueDepth() }

// QueueLimit returns the observed queue's or pool's configured limit, or zero.
func (observation Observation) QueueLimit() int { return observation.value.QueueLimit() }

// Duration returns how long the observed step took, or zero.
func (observation Observation) Duration() time.Duration { return observation.value.Duration() }

// AggregateCount returns the number of items the observation stands for, such
// as events in a batch or rows deleted.
func (observation Observation) AggregateCount() int64 { return observation.value.AggregateCount() }

// Observer receives event-pipeline observations. The runtime implements it by
// forwarding to the application Config's observe.Observer; a transport that
// reports its own telemetry, such as events/nats, takes one in its config.
// ObserveEvent is called
// synchronously from the publisher, subscription hubs and transports, possibly
// from many goroutines at once, so it must be fast and safe for concurrent
// use. A panic in it is recovered and ignored.
type Observer interface {
	ObserveEvent(context.Context, Observation)
}

// Observe invokes untrusted instrumentation without allowing a panic to alter
// transport, publisher, or subscription correctness.
func Observe(observer Observer, ctx context.Context, model golem.ModelID, action golem.EventAction, kind ObservationKind, outcome Outcome, reason SuppressionReason, attempt, depth, limit int, duration time.Duration, count int64) {
	if observer == nil {
		return
	}
	// Observation is a deliberately closed, label-only telemetry surface. Drop
	// malformed producer input instead of forwarding attacker-controlled strings
	// or nonsensical counters into an application observer.
	if !validObservationKind(kind) || !validOutcome(outcome) || !validSuppressionReason(reason) || !validObservationAction(action) || attempt < 0 || depth < 0 || limit < 0 || duration < 0 || count < 0 {
		return
	}
	observation := Observation{value: internalvalue.NewObservation(model, action, string(kind), string(outcome), string(reason), attempt, depth, limit, duration, count)}
	func() {
		defer func() { _ = recover() }()
		observer.ObserveEvent(ctx, observation)
	}()
}

func validObservationKind(kind ObservationKind) bool {
	switch kind {
	case ObservationPublisherClaim, ObservationPublisherAttempt, ObservationPublisherAck,
		ObservationPublisherRetry, ObservationPublisherBlock, ObservationRetention,
		ObservationDepthPending, ObservationDepthBlocked, ObservationDepthRetired,
		ObservationTransportReceive, ObservationTransportReconnect, ObservationHubMembership,
		ObservationEvaluation, ObservationDelivery, ObservationSuppression, ObservationOverflow,
		ObservationCancellation, ObservationCDCReceive, ObservationCDCAck, ObservationLifecycleFailure,
		ObservationTopology, ObservationDeleteCoverage, ObservationDeleteSnapshotOversize:
		return true
	default:
		return false
	}
}

func validOutcome(outcome Outcome) bool {
	switch outcome {
	case OutcomeSuccess, OutcomeFailure, OutcomeSuppressed, OutcomeCancelled:
		return true
	default:
		return false
	}
}

func validSuppressionReason(reason SuppressionReason) bool {
	switch reason {
	case "", SuppressionFiltered, SuppressionUnauthorized, SuppressionDeletionUnverifiable,
		SuppressionEntityAbsent, SuppressionDeleteFiltered, SuppressionCorrelatedGolemWrite,
		SuppressionDeleteOverDelivered, SuppressionCDCSuperseded:
		return true
	default:
		return false
	}
}

func validObservationAction(action golem.EventAction) bool {
	switch action {
	case "", golem.EventCreated, golem.EventUpdated, golem.EventDeleted, golem.EventExited:
		return true
	default:
		return false
	}
}
