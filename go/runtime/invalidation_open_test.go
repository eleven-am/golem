package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/events"
	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
)

func TestCallerInvalidationsWithAnEndedContextIsCancelled(t *testing.T) {
	caller := &Caller[string, struct{}]{app: &App[string, struct{}]{invalidations: &invalidationRuntime{}}, policies: &policyruntime.Set{}, execution: 1}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	stream, err := CallerInvalidations(ended, caller, "operation", nil)
	if stream != nil {
		_ = stream.Close()
		t.Fatal("an ended context opened an invalidation stream")
	}
	if code, ok := events.CodeOf(err); !ok || code != events.CodeSubscriptionCancelled || !errors.Is(err, context.Canceled) {
		t.Fatalf("open error = %v, want %s wrapping the context error", err, events.CodeSubscriptionCancelled)
	}
}
