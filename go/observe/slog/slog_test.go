package slog

import (
	"context"
	"encoding/json"
	standardslog "log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	internalvalue "github.com/eleven-am/golem/go/internal/observation"
	"github.com/eleven-am/golem/go/observe"
)

type captureHandler struct {
	mu      sync.Mutex
	records []standardslog.Record
	ready   chan struct{}
}

func (*captureHandler) Enabled(context.Context, standardslog.Level) bool { return true }
func (handler *captureHandler) Handle(_ context.Context, record standardslog.Record) error {
	handler.mu.Lock()
	handler.records = append(handler.records, record.Clone())
	handler.mu.Unlock()
	select {
	case handler.ready <- struct{}{}:
	default:
	}
	return nil
}
func (handler *captureHandler) WithAttrs([]standardslog.Attr) standardslog.Handler { return handler }
func (handler *captureHandler) WithGroup(string) standardslog.Handler              { return handler }

func TestSlogAdapterEmitsOnlyStableClosedAttributes(t *testing.T) {
	handler := &captureHandler{ready: make(chan struct{}, 1)}
	adapter, err := New(Config{Logger: standardslog.New(handler), QueueCapacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	model := golem.ModelID{15: 9}
	internalvalue.Emit(adapter, internalvalue.Value{
		KindValue: string(observe.KindMutation), PhaseValue: string(observe.PhaseFinish),
		OutcomeValue: string(observe.OutcomeRefused), ReasonValue: string(observe.ReasonAuthorization),
		ProviderValue: golem.PostgreSQL, ModelIDValue: model, OperationValue: string(observe.OperationMutationUpdate),
		DurationValue: 7 * time.Millisecond, StatementCountValue: 3, AttemptValue: 2,
		QueueDepthValue: 4, QueueLimitValue: 8, AggregateCountValue: 5,
	})
	select {
	case <-handler.ready:
	case <-time.After(time.Second):
		t.Fatal("slog record not delivered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := adapter.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.records) != 1 || handler.records[0].Message != "golem.observation.v1" || handler.records[0].Level != standardslog.LevelInfo {
		t.Fatalf("records=%v", handler.records)
	}
	got := make(map[string]any)
	handler.records[0].Attrs(func(attribute standardslog.Attr) bool {
		got[attribute.Key] = attribute.Value.Any()
		return true
	})
	want := map[string]any{
		"golem.kind": "mutation", "golem.phase": "finish", "golem.outcome": "refused",
		"golem.reason": "authorization", "golem.provider": "postgresql",
		"golem.operation": "mutation.update", "golem.model_id": "00000000000000000000000000000009",
		"golem.duration_ns": int64(7 * time.Millisecond), "golem.statement_count": int64(3),
		"golem.attempt": int64(2), "golem.queue_depth": int64(4), "golem.queue_limit": int64(8),
		"golem.aggregate_count": int64(5), "golem.queue.type": "",
	}
	if len(got) != len(want) {
		t.Fatalf("attribute count=%d values=%v", len(got), got)
	}
	for key, expected := range want {
		if got[key] != expected {
			t.Fatalf("attribute %s=%v want %v", key, got[key], expected)
		}
	}
}

func TestSlogAdapterRequiresLogger(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("nil logger accepted")
	}
}

func TestSlogAdapterDefaultsByOutcome(t *testing.T) {
	cases := []struct {
		outcome observe.Outcome
		level   standardslog.Level
	}{
		{observe.OutcomeSuccess, standardslog.LevelDebug},
		{observe.OutcomeSuppressed, standardslog.LevelDebug},
		{observe.OutcomeRetrying, standardslog.LevelInfo},
		{observe.OutcomeCancelled, standardslog.LevelInfo},
		{observe.OutcomeRefused, standardslog.LevelInfo},
		{observe.OutcomeFailure, standardslog.LevelWarn},
		{observe.OutcomeOverflow, standardslog.LevelWarn},
	}
	for _, test := range cases {
		t.Run(string(test.outcome), func(t *testing.T) {
			handler := &captureHandler{ready: make(chan struct{}, 1)}
			adapter := newTestAdapter(t, Config{Logger: standardslog.New(handler)})
			emitTestOutcome(adapter, test.outcome)
			assertSlogLevel(t, handler, test.level)
		})
	}
}

func TestSlogAdapterUsesConfiguredLevel(t *testing.T) {
	handler := &captureHandler{ready: make(chan struct{}, 1)}
	adapter := newTestAdapter(t, Config{
		Logger: standardslog.New(handler),
		Level: func(value observe.Observation) standardslog.Level {
			if value.Kind() == observe.KindRead && value.Outcome() == observe.OutcomeSuccess {
				return standardslog.LevelError
			}
			return standardslog.LevelDebug
		},
	})
	emitTestOutcome(adapter, observe.OutcomeSuccess)
	assertSlogLevel(t, handler, standardslog.LevelError)
}

func assertSlogLevel(t *testing.T, handler *captureHandler, want standardslog.Level) {
	t.Helper()
	select {
	case <-handler.ready:
	case <-time.After(time.Second):
		t.Fatal("slog record not delivered")
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.records) != 1 {
		t.Fatalf("record count = %d, want 1", len(handler.records))
	}
	if got := handler.records[0].Level; got != want {
		t.Fatalf("level = %s, want %s", got, want)
	}
}

type slogOutput chan []byte

func (output slogOutput) Write(value []byte) (int, error) {
	output <- slices.Clone(value)
	return len(value), nil
}

func TestSlogAdapterHonorsJSONHandlerThreshold(t *testing.T) {
	type logRecord struct {
		Outcome observe.Outcome `json:"golem.outcome"`
		Level   string          `json:"level"`
	}
	cases := []struct {
		level standardslog.Level
		want  []logRecord
	}{
		{standardslog.LevelInfo, []logRecord{
			{observe.OutcomeRetrying, "INFO"},
			{observe.OutcomeFailure, "WARN"},
			{observe.OutcomeOverflow, "WARN"},
		}},
		{standardslog.LevelWarn, []logRecord{
			{observe.OutcomeFailure, "WARN"},
			{observe.OutcomeOverflow, "WARN"},
		}},
	}
	for _, test := range cases {
		t.Run(test.level.String(), func(t *testing.T) {
			outcomes := []observe.Outcome{
				observe.OutcomeSuccess, observe.OutcomeSuppressed, observe.OutcomeRetrying,
				observe.OutcomeFailure, observe.OutcomeOverflow,
			}
			output := make(slogOutput, len(outcomes))
			handler := standardslog.NewJSONHandler(output, &standardslog.HandlerOptions{Level: test.level})
			adapter := newTestAdapter(t, Config{Logger: standardslog.New(handler)})
			for _, outcome := range outcomes {
				emitTestOutcome(adapter, outcome)
			}
			deadline := time.NewTimer(time.Second)
			defer deadline.Stop()
			var records []logRecord
			for {
				select {
				case raw := <-output:
					var record logRecord
					if err := json.Unmarshal(raw, &record); err != nil {
						t.Fatal(err)
					}
					records = append(records, record)
					if record.Outcome == observe.OutcomeOverflow {
						if !slices.Equal(records, test.want) {
							t.Fatalf("observations = %v, want %v", records, test.want)
						}
						return
					}
				case <-deadline.C:
					t.Fatalf("overflow observation did not reach the handler, received %v", records)
				}
			}
		})
	}
}

func newTestAdapter(t *testing.T, config Config) *Adapter {
	t.Helper()
	adapter, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := adapter.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return adapter
}

func emitTestOutcome(adapter *Adapter, outcome observe.Outcome) {
	internalvalue.Emit(adapter, internalvalue.Value{
		KindValue:      string(observe.KindRead),
		PhaseValue:     string(observe.PhaseFinish),
		OperationValue: string(observe.OperationReadFindMany),
		OutcomeValue:   string(outcome),
	})
}
