// Package slog exports Golem observations through the standard library's
// structured logger using only the checked, closed telemetry vocabulary.
package slog

import (
	"context"
	"errors"
	standardslog "log/slog"

	"github.com/eleven-am/golem/go/observe"
	adapterinternal "github.com/eleven-am/golem/go/observe/internal/adapter"
)

// Config configures New.
type Config struct {
	// Logger receives one record per observation. It is required.
	Logger *standardslog.Logger
	// QueueCapacity is the number of observations queued for logging. Zero
	// means observe.DefaultQueueCapacity; otherwise it must be between 1 and
	// observe.MaximumQueueCapacity.
	QueueCapacity int
	// Level chooses the level of each record. Nil uses DEBUG for success and
	// suppressed outcomes, WARN for failure and overflow, and INFO for the
	// rest.
	Level func(observe.Observation) standardslog.Level
}

// Adapter is an observe.Observer that writes each observation to a
// slog.Logger with a fixed set of attributes. It queues observations and logs
// them on a background goroutine, so it never blocks Golem.
type Adapter struct {
	dispatcher *observe.Dispatcher
}

// New returns an Adapter that logs to config.Logger. It fails when Logger is
// nil or QueueCapacity is out of range. Call Shutdown to stop it.
func New(config Config) (*Adapter, error) {
	if config.Logger == nil {
		return nil, errors.New("GOLEM_OBSERVE_SLOG_CONFIG: logger is required")
	}
	if config.Level == nil {
		config.Level = defaultLevel
	}
	target := sink{logger: config.Logger, level: config.Level}
	dispatcher, err := observe.NewDispatcher(target, observe.DispatcherConfig{QueueCapacity: config.QueueCapacity})
	if err != nil {
		return nil, err
	}
	return &Adapter{dispatcher: dispatcher}, nil
}

// ObserveGolem queues value for logging without blocking; it is dropped and
// counted in Dropped when the queue is full or the adapter has shut down.
func (adapter *Adapter) ObserveGolem(ctx context.Context, value observe.Observation) {
	if adapter != nil {
		adapter.dispatcher.ObserveGolem(ctx, value)
	}
}

// Dropped returns the number of observations dropped so far.
func (adapter *Adapter) Dropped() uint64 {
	if adapter == nil {
		return 0
	}
	return adapter.dispatcher.Dropped()
}

// Shutdown stops the adapter as observe.Dispatcher.Shutdown does: queued
// observations not yet logged are dropped.
func (adapter *Adapter) Shutdown(ctx context.Context) error {
	if adapter == nil {
		return nil
	}
	return adapter.dispatcher.Shutdown(ctx)
}

type sink struct {
	logger *standardslog.Logger
	level  func(observe.Observation) standardslog.Level
}

func defaultLevel(value observe.Observation) standardslog.Level {
	switch value.Outcome() {
	case observe.OutcomeSuccess, observe.OutcomeSuppressed:
		return standardslog.LevelDebug
	case observe.OutcomeFailure, observe.OutcomeOverflow:
		return standardslog.LevelWarn
	default:
		return standardslog.LevelInfo
	}
}

func (target sink) ObserveGolem(ctx context.Context, value observe.Observation) {
	record := adapterinternal.Normalize(value)
	target.logger.LogAttrs(ctx, target.level(value), adapterinternal.SlogMessage,
		standardslog.String(adapterinternal.AttributeNames[0], record.Kind),
		standardslog.String(adapterinternal.AttributeNames[1], record.Phase),
		standardslog.String(adapterinternal.AttributeNames[2], record.Outcome),
		standardslog.String(adapterinternal.AttributeNames[3], record.Reason),
		standardslog.String(adapterinternal.AttributeNames[4], record.Provider),
		standardslog.String(adapterinternal.AttributeNames[5], record.Operation),
		standardslog.String(adapterinternal.AttributeNames[6], record.ModelID),
		standardslog.Int64(adapterinternal.AttributeNames[7], record.DurationNS),
		standardslog.Int64(adapterinternal.AttributeNames[8], record.StatementCount),
		standardslog.Int64(adapterinternal.AttributeNames[9], record.Attempt),
		standardslog.Int64(adapterinternal.AttributeNames[10], record.QueueDepth),
		standardslog.Int64(adapterinternal.AttributeNames[11], record.QueueLimit),
		standardslog.Int64(adapterinternal.AttributeNames[12], record.AggregateCount),
		standardslog.String(adapterinternal.AttributeNames[13], record.QueueType),
	)
}
