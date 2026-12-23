package events

import (
	"time"

	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
)

// RetentionDisabled turns automatic event retention off. Assigned to
// Limits.RetentionEvery it stops the publisher deleting delivered outbox rows
// at all, so they survive until an operator runs retention. It is the only
// negative duration Limits accepts.
const RetentionDisabled = time.Duration(-1)

// MinimumRecheckInterval is the shortest non-zero interval accepted for
// Limits.RevalidateEvery and for a GraphQL SubscriptionRecheck.
const MinimumRecheckInterval = time.Second

// Limits bounds the event publisher, subscription hubs and the GraphQL
// WebSocket and SSE transports. Set it as the application Config's
// EventLimits; Open passes it through NormalizeLimits and fails with
// GOLEM_EVENT_CONFIG when a value is out of range. A zero field takes its
// default from DefaultLimits, and no field may exceed its value in
// MaximumLimits.
type Limits struct {
	// ClaimRows is the most causations, one committed transaction's events
	// each, the publisher leases from the outbox in one claim; it claims no
	// more than PublisherConcurrency at once. Default 64, at most 1024.
	ClaimRows int
	// PublisherConcurrency is the most causations the publisher publishes at
	// the same time. Default 8, at most 128.
	PublisherConcurrency int
	// LeaseDuration is how long a claimed causation stays leased to one
	// publisher before another may claim it. Default 30s, at most 10m.
	LeaseDuration time.Duration
	// PublishTimeout bounds one EventTransport.Publish call. Default 15s, at
	// most 2m.
	PublishTimeout time.Duration
	// RetryBase is the first delay of the jittered exponential backoff used
	// after a failed publish or claim, a lost transport stream and a refused
	// publisher lock. Default 250ms, at most 1m, and not above RetryCap.
	RetryBase time.Duration
	// RetryCap is the longest delay of that backoff. Default 5m, at most 24h.
	RetryCap time.Duration
	// MaxEncodedEventBytes is the largest encoded event the application
	// publishes or decodes. A cross-process transport must report a payload
	// limit at least this large. Default 2 MiB, at most 16 MiB.
	MaxEncodedEventBytes int
	// MaxEncodedBatchBytes is the most encoded bytes one publisher claim or
	// one CDC batch may hold. Default 16 MiB, at most 64 MiB, and not below
	// MaxEncodedEventBytes.
	MaxEncodedBatchBytes int
	// SubscriberQueue is the number of events buffered for one subscriber. A
	// subscriber whose queue fills ends with CodeSubscriptionOverflow. Default
	// 64, at most 4096.
	SubscriberQueue int
	// HubInputQueue is the number of notices buffered between the transport
	// and one model's subscription hub. Default 256, at most 16384.
	HubInputQueue int
	// EvaluationConcurrency is the number of events one model's subscription
	// hub judges against its subscribers at the same time. Default 32, at most
	// 256.
	EvaluationConcurrency int
	// MaxSubscriptionsPerConnection is the most subscriptions one GraphQL
	// WebSocket connection may hold; one more is refused with
	// CodeSubscriptionLimit and the connection stays open. Default 32, at most
	// 256.
	MaxSubscriptionsPerConnection int
	// ConnectionInitBytes is the largest GraphQL WebSocket connection_init
	// payload accepted. Default 64 KiB, at most 1 MiB.
	ConnectionInitBytes int
	// ConnectionInitTimeout is how long a GraphQL WebSocket connection may
	// take to send connection_init. Default 10s, at most 1m.
	ConnectionInitTimeout time.Duration
	// KeepAlive is the interval of SSE keep-alive comments and WebSocket
	// pings. Default 30s, at most 5m.
	KeepAlive time.Duration
	// WebSocketKeepAlive is a deprecated alias of KeepAlive. Setting both to
	// different non-zero values is refused; after normalization it equals
	// KeepAlive.
	WebSocketKeepAlive time.Duration
	// WebSocketPongTimeout is how long a WebSocket connection may take to
	// answer a ping. Default 10s, at most 1m.
	WebSocketPongTimeout time.Duration
	// ShutdownGrace is how long the publisher, CDC adapters and live
	// GraphQL streams are given to finish when they are stopped. Default 15s,
	// at most 2m.
	ShutdownGrace time.Duration
	// RetentionDeleteRows is the most outbox fact rows one automatic
	// retention pass deletes. Default and minimum 1000, at most 4096.
	RetentionDeleteRows int
	// RetentionAge is how old a delivered causation must be before automatic
	// retention deletes it. Default 30 days, at least 1h, at most 10 years.
	RetentionAge time.Duration
	// RetentionEvery is the interval between automatic retention passes run by
	// the publisher. Default 1m, at least 1m, at most 24h. Set it to
	// RetentionDisabled to turn automatic retention off.
	RetentionEvery time.Duration
	// RequireExclusiveProcessLocalPublisher makes a publisher with a
	// process-local transport on PostgreSQL fail with GOLEM_EVENT_CONFIG when
	// it cannot hold the exclusive publisher lock, instead of only reporting
	// an ObservationTopology failure. It has no effect on SQLite or with a
	// cross-process transport.
	RequireExclusiveProcessLocalPublisher bool
	// RevalidateEvery is the interval at which every stream's principal, read
	// grant and read hooks are checked again, and the socket deadline for a
	// principal marked golem.WithoutCredentialExpiry. Zero, the default,
	// turns it off; otherwise at least 1s, at most 24h.
	RevalidateEvery time.Duration
	// MaxSubscriptionsPerPrincipal is the most streams one principal may hold
	// in this process across Go, WebSocket and SSE; one more fails with
	// CodeSubscriptionLimit. Zero, the default, sets no cap; at most 65536. A
	// non-zero value requires Config.SubscriptionPrincipalKey.
	MaxSubscriptionsPerPrincipal int
}

var defaultLimits = Limits{
	ClaimRows: 64, PublisherConcurrency: 8, LeaseDuration: 30 * time.Second,
	PublishTimeout: 15 * time.Second, RetryBase: 250 * time.Millisecond,
	RetryCap: 5 * time.Minute, MaxEncodedEventBytes: 2 << 20, MaxEncodedBatchBytes: 16 << 20,
	SubscriberQueue: 64, HubInputQueue: 256, EvaluationConcurrency: 32,
	MaxSubscriptionsPerConnection: 32, ConnectionInitBytes: 64 << 10,
	ConnectionInitTimeout: 10 * time.Second, KeepAlive: 30 * time.Second, WebSocketKeepAlive: 30 * time.Second, WebSocketPongTimeout: 10 * time.Second, ShutdownGrace: 15 * time.Second,
	RetentionDeleteRows: eventprovider.MaximumCausationFacts, RetentionAge: 30 * 24 * time.Hour, RetentionEvery: time.Minute,
}

var maximumLimits = Limits{
	ClaimRows: 1024, PublisherConcurrency: 128, LeaseDuration: 10 * time.Minute,
	PublishTimeout: 2 * time.Minute, RetryBase: time.Minute,
	RetryCap: 24 * time.Hour, MaxEncodedEventBytes: 16 << 20, MaxEncodedBatchBytes: 64 << 20,
	SubscriberQueue: 4096, HubInputQueue: 16384, EvaluationConcurrency: 256,
	MaxSubscriptionsPerConnection: 256, ConnectionInitBytes: 1 << 20,
	ConnectionInitTimeout: time.Minute, KeepAlive: 5 * time.Minute, WebSocketKeepAlive: 5 * time.Minute, WebSocketPongTimeout: time.Minute, ShutdownGrace: 2 * time.Minute,
	RetentionDeleteRows: 4096, RetentionAge: 10 * 365 * 24 * time.Hour, RetentionEvery: 24 * time.Hour,
	RevalidateEvery: 24 * time.Hour, MaxSubscriptionsPerPrincipal: 1 << 16,
}

// RetentionEnabled reports whether the publisher deletes delivered outbox rows
// on its own. It is false only when RetentionEvery is RetentionDisabled.
func (limits Limits) RetentionEnabled() bool {
	return limits.RetentionEvery != RetentionDisabled
}

// DefaultLimits returns the value NormalizeLimits gives each zero field.
func DefaultLimits() Limits { return defaultLimits }

// MaximumLimits returns the largest value NormalizeLimits accepts for each
// field.
func MaximumLimits() Limits { return maximumLimits }

// NormalizeLimits fills each zero field of input from DefaultLimits and checks
// every field against its range, returning the result. It fails with
// CodeEventConfig, naming the field, when a value is negative (other than
// RetentionEvery set to RetentionDisabled), above MaximumLimits, below its
// minimum, or inconsistent with another field.
func NormalizeLimits(input Limits) (Limits, error) {
	output := input
	keepAliveName := "KeepAlive"
	if output.KeepAlive != 0 && output.WebSocketKeepAlive != 0 && output.KeepAlive != output.WebSocketKeepAlive {
		return Limits{}, Failf(CodeEventConfig, "KeepAlive (%s) and WebSocketKeepAlive (%s) must match when both are set", output.KeepAlive, output.WebSocketKeepAlive)
	}
	if output.KeepAlive == 0 && output.WebSocketKeepAlive != 0 {
		output.KeepAlive, keepAliveName = output.WebSocketKeepAlive, "WebSocketKeepAlive"
	}
	integers := []struct {
		name              string
		value             *int
		fallback, maximum int
	}{
		{"ClaimRows", &output.ClaimRows, defaultLimits.ClaimRows, maximumLimits.ClaimRows},
		{"PublisherConcurrency", &output.PublisherConcurrency, defaultLimits.PublisherConcurrency, maximumLimits.PublisherConcurrency},
		{"MaxEncodedEventBytes", &output.MaxEncodedEventBytes, defaultLimits.MaxEncodedEventBytes, maximumLimits.MaxEncodedEventBytes},
		{"MaxEncodedBatchBytes", &output.MaxEncodedBatchBytes, defaultLimits.MaxEncodedBatchBytes, maximumLimits.MaxEncodedBatchBytes},
		{"SubscriberQueue", &output.SubscriberQueue, defaultLimits.SubscriberQueue, maximumLimits.SubscriberQueue},
		{"HubInputQueue", &output.HubInputQueue, defaultLimits.HubInputQueue, maximumLimits.HubInputQueue},
		{"EvaluationConcurrency", &output.EvaluationConcurrency, defaultLimits.EvaluationConcurrency, maximumLimits.EvaluationConcurrency},
		{"MaxSubscriptionsPerConnection", &output.MaxSubscriptionsPerConnection, defaultLimits.MaxSubscriptionsPerConnection, maximumLimits.MaxSubscriptionsPerConnection},
		{"ConnectionInitBytes", &output.ConnectionInitBytes, defaultLimits.ConnectionInitBytes, maximumLimits.ConnectionInitBytes},
		{"RetentionDeleteRows", &output.RetentionDeleteRows, defaultLimits.RetentionDeleteRows, maximumLimits.RetentionDeleteRows},
		{"MaxSubscriptionsPerPrincipal", &output.MaxSubscriptionsPerPrincipal, defaultLimits.MaxSubscriptionsPerPrincipal, maximumLimits.MaxSubscriptionsPerPrincipal},
	}
	for _, item := range integers {
		if *item.value == 0 {
			*item.value = item.fallback
		}
		if *item.value < 0 {
			return Limits{}, Failf(CodeEventConfig, "%s must not be negative, got %d", item.name, *item.value)
		}
		if *item.value > item.maximum {
			return Limits{}, Failf(CodeEventConfig, "%s must not exceed %d, got %d", item.name, item.maximum, *item.value)
		}
	}
	durations := []struct {
		name              string
		value             *time.Duration
		fallback, maximum time.Duration
	}{
		{"LeaseDuration", &output.LeaseDuration, defaultLimits.LeaseDuration, maximumLimits.LeaseDuration},
		{"PublishTimeout", &output.PublishTimeout, defaultLimits.PublishTimeout, maximumLimits.PublishTimeout},
		{"RetryBase", &output.RetryBase, defaultLimits.RetryBase, maximumLimits.RetryBase},
		{"RetryCap", &output.RetryCap, defaultLimits.RetryCap, maximumLimits.RetryCap},
		{"ConnectionInitTimeout", &output.ConnectionInitTimeout, defaultLimits.ConnectionInitTimeout, maximumLimits.ConnectionInitTimeout},
		{keepAliveName, &output.KeepAlive, defaultLimits.KeepAlive, maximumLimits.KeepAlive},
		{"WebSocketPongTimeout", &output.WebSocketPongTimeout, defaultLimits.WebSocketPongTimeout, maximumLimits.WebSocketPongTimeout},
		{"ShutdownGrace", &output.ShutdownGrace, defaultLimits.ShutdownGrace, maximumLimits.ShutdownGrace},
		{"RetentionAge", &output.RetentionAge, defaultLimits.RetentionAge, maximumLimits.RetentionAge},
		{"RevalidateEvery", &output.RevalidateEvery, defaultLimits.RevalidateEvery, maximumLimits.RevalidateEvery},
	}
	if output.RetentionEnabled() {
		durations = append(durations, struct {
			name              string
			value             *time.Duration
			fallback, maximum time.Duration
		}{"RetentionEvery", &output.RetentionEvery, defaultLimits.RetentionEvery, maximumLimits.RetentionEvery})
	}
	for _, item := range durations {
		if *item.value == 0 {
			*item.value = item.fallback
		}
		if *item.value < 0 {
			return Limits{}, Failf(CodeEventConfig, "%s must not be negative, got %s", item.name, *item.value)
		}
		if *item.value > item.maximum {
			return Limits{}, Failf(CodeEventConfig, "%s must not exceed %s, got %s", item.name, item.maximum, *item.value)
		}
	}
	output.WebSocketKeepAlive = output.KeepAlive
	if output.RetryBase > output.RetryCap {
		return Limits{}, Failf(CodeEventConfig, "RetryBase (%s) must not exceed RetryCap (%s)", output.RetryBase, output.RetryCap)
	}
	if output.MaxEncodedBatchBytes < output.MaxEncodedEventBytes {
		return Limits{}, Failf(CodeEventConfig, "MaxEncodedBatchBytes (%d) must not be below MaxEncodedEventBytes (%d)", output.MaxEncodedBatchBytes, output.MaxEncodedEventBytes)
	}
	if output.RevalidateEvery != 0 && output.RevalidateEvery < MinimumRecheckInterval {
		return Limits{}, Failf(CodeEventConfig, "RevalidateEvery must be at least %s or 0, got %s", MinimumRecheckInterval, output.RevalidateEvery)
	}
	if output.RetentionAge < time.Hour {
		return Limits{}, Failf(CodeEventConfig, "RetentionAge must be at least 1h, got %s", output.RetentionAge)
	}
	if output.RetentionEnabled() && output.RetentionEvery < time.Minute {
		return Limits{}, Failf(CodeEventConfig, "RetentionEvery must be at least 1m or RetentionDisabled, got %s", output.RetentionEvery)
	}
	if output.RetentionDeleteRows < eventprovider.MaximumCausationFacts {
		return Limits{}, Failf(CodeEventConfig, "RetentionDeleteRows must be at least %d, got %d", eventprovider.MaximumCausationFacts, output.RetentionDeleteRows)
	}
	return output, nil
}

// MemoryLimits configures NewMemoryTransport.
type MemoryLimits struct {
	// Buffer is the number of notices queued for each stream. A stream whose
	// queue cannot take a published batch ends with CodeEventTransport, which
	// ends its subscribers with CodeSubscriptionResync. Default 256, at most
	// 16384.
	Buffer int
}

func normalizeMemoryLimits(input MemoryLimits) (MemoryLimits, error) {
	if input.Buffer == 0 {
		input.Buffer = defaultLimits.HubInputQueue
	}
	if input.Buffer < 0 {
		return MemoryLimits{}, Failf(CodeEventConfig, "Buffer must not be negative, got %d", input.Buffer)
	}
	if input.Buffer > maximumLimits.HubInputQueue {
		return MemoryLimits{}, Failf(CodeEventConfig, "Buffer must not exceed %d, got %d", maximumLimits.HubInputQueue, input.Buffer)
	}
	return input, nil
}
