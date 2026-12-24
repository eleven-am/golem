package runtime

import (
	"context"
	"io"
	"sync"

	"github.com/eleven-am/golem/go/events"
)

// invalidationLifecycle owns the single terminal transition of one operation
// invalidation subscription: it records why the subscription ended, cancels
// the subscription context, returns the subscriber reservation and closes
// every member stream it adopted. Its context is done only after the terminal
// failure is recorded.
type invalidationLifecycle struct {
	context   context.Context
	cancel    context.CancelFunc
	release   func()
	mu        sync.Mutex
	ended     bool
	failure   error
	streams   []io.Closer
	stopWatch func() bool
}

// newInvalidationLifecycle starts a lifecycle that holds the reservation
// returned by release. The lifecycle context keeps the values of ctx but not
// its cancellation: when ctx ends, the lifecycle ends with a
// GOLEM_SUBSCRIPTION_CANCELLED failure wrapping the context error.
func newInvalidationLifecycle(ctx context.Context, release func()) *invalidationLifecycle {
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	lifecycle := &invalidationLifecycle{context: lifetime, cancel: cancel, release: release}
	lifecycle.mu.Lock()
	lifecycle.stopWatch = context.AfterFunc(ctx, func() { lifecycle.end(events.Cancelled(ctx.Err())) })
	lifecycle.mu.Unlock()
	return lifecycle
}

// end ends the subscription with failure. Only the first call has an effect:
// it records failure, cancels the lifecycle context, releases the reservation
// once and closes the adopted streams. It may be called concurrently and from
// the drop callback of a stream it is closing.
func (lifecycle *invalidationLifecycle) end(failure error) {
	lifecycle.mu.Lock()
	if lifecycle.ended {
		lifecycle.mu.Unlock()
		return
	}
	lifecycle.ended = true
	lifecycle.failure = failure
	streams := lifecycle.streams
	lifecycle.streams = nil
	lifecycle.mu.Unlock()
	lifecycle.stopWatch()
	lifecycle.cancel()
	lifecycle.release()
	for _, stream := range streams {
		_ = stream.Close()
	}
}

// adopt hands a member stream to the lifecycle, which closes it when the
// subscription ends. It reports false, after closing stream, when the
// subscription has already ended.
func (lifecycle *invalidationLifecycle) adopt(stream io.Closer) bool {
	lifecycle.mu.Lock()
	if lifecycle.ended {
		lifecycle.mu.Unlock()
		_ = stream.Close()
		return false
	}
	lifecycle.streams = append(lifecycle.streams, stream)
	lifecycle.mu.Unlock()
	return true
}

// finished reports whether the subscription has ended.
func (lifecycle *invalidationLifecycle) finished() bool {
	lifecycle.mu.Lock()
	defer lifecycle.mu.Unlock()
	return lifecycle.ended
}

// wait blocks until the subscription ends and returns its recorded failure.
// When ctx ends first, it returns a GOLEM_SUBSCRIPTION_CANCELLED failure
// wrapping the context error and the subscription stays open.
func (lifecycle *invalidationLifecycle) wait(ctx context.Context) error {
	if ctx == nil {
		return events.Failure(events.CodeSubscriptionCancelled)
	}
	select {
	case <-lifecycle.context.Done():
		return lifecycle.terminalFailure()
	default:
	}
	select {
	case <-ctx.Done():
		return events.Cancelled(ctx.Err())
	case <-lifecycle.context.Done():
		return lifecycle.terminalFailure()
	}
}

func (lifecycle *invalidationLifecycle) terminalFailure() error {
	lifecycle.mu.Lock()
	defer lifecycle.mu.Unlock()
	return lifecycle.failure
}
