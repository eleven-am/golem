package observe

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

const (
	DefaultQueueCapacity = 1024
	MaximumQueueCapacity = 65536
)

// DispatcherConfig configures NewDispatcher.
type DispatcherConfig struct {
	// QueueCapacity is the number of observations queued for the target.
	// Zero means DefaultQueueCapacity; otherwise it must be between 1 and
	// MaximumQueueCapacity.
	QueueCapacity int
}

// Dispatcher is a nonblocking, bounded, single-worker Observer. Shutdown
// closes intake immediately and drops records that have not begun delivery.
type Dispatcher struct {
	target  Observer
	queue   chan Observation
	stop    chan struct{}
	done    chan struct{}
	mu      sync.Mutex
	closed  bool
	dropped atomic.Uint64
}

// NewDispatcher returns a Dispatcher that delivers observations to target on
// one background goroutine, so a slow target never blocks Golem. Each delivery
// gets a context with a 100ms deadline, and a panic in target is recovered. It
// fails when target is nil or QueueCapacity is out of range. Call Shutdown to
// stop the goroutine.
func NewDispatcher(target Observer, config DispatcherConfig) (*Dispatcher, error) {
	if target == nil {
		return nil, errors.New("GOLEM_OBSERVE_CONFIG: target observer is required")
	}
	capacity := config.QueueCapacity
	if capacity == 0 {
		capacity = DefaultQueueCapacity
	}
	if capacity < 1 || capacity > MaximumQueueCapacity {
		return nil, fmt.Errorf("GOLEM_OBSERVE_CONFIG: queue capacity must be between 1 and %d", MaximumQueueCapacity)
	}
	dispatcher := &Dispatcher{
		target: target,
		queue:  make(chan Observation, capacity),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go dispatcher.run()
	return dispatcher, nil
}

// ObserveGolem queues value for delivery without blocking. The observation is
// dropped and counted in Dropped when the queue is full or the dispatcher has
// shut down. It is safe for concurrent use.
func (dispatcher *Dispatcher) ObserveGolem(_ context.Context, value Observation) {
	if dispatcher == nil || !valid(value.value) {
		return
	}
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	if dispatcher.closed {
		dispatcher.dropped.Add(1)
		return
	}
	select {
	case dispatcher.queue <- value:
	default:
		dispatcher.dropped.Add(1)
	}
}

// Dropped returns the number of observations dropped so far, because the
// queue was full or the dispatcher was shutting down.
func (dispatcher *Dispatcher) Dropped() uint64 {
	if dispatcher == nil {
		return 0
	}
	return dispatcher.dropped.Load()
}

// Shutdown stops accepting observations, drops those not yet being delivered,
// and waits for an in-flight delivery to finish. It returns ctx's error if ctx
// ends first, and an error when ctx is nil. It is safe to call more than once.
func (dispatcher *Dispatcher) Shutdown(ctx context.Context) error {
	if dispatcher == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("GOLEM_OBSERVE_SHUTDOWN: context is required")
	}
	dispatcher.mu.Lock()
	if !dispatcher.closed {
		dispatcher.closed = true
		close(dispatcher.stop)
		dispatcher.dropPending(nil)
	}
	dispatcher.mu.Unlock()
	select {
	case <-dispatcher.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (dispatcher *Dispatcher) run() {
	defer close(dispatcher.done)
	for {
		select {
		case <-dispatcher.stop:
			dispatcher.dropPending(nil)
			return
		default:
		}
		select {
		case <-dispatcher.stop:
			dispatcher.dropPending(nil)
			return
		case value := <-dispatcher.queue:
			dispatcher.mu.Lock()
			closed := dispatcher.closed
			dispatcher.mu.Unlock()
			if closed {
				dispatcher.dropPending(&value)
				return
			}
			dispatcher.deliver(value)
		}
	}
}

func (dispatcher *Dispatcher) deliver(value Observation) {
	ctx, cancel := context.WithTimeout(context.Background(), observationDeadline)
	defer cancel()
	defer func() { _ = recover() }()
	dispatcher.target.ObserveGolem(ctx, value)
}

func (dispatcher *Dispatcher) dropPending(first *Observation) {
	if first != nil {
		dispatcher.dropped.Add(1)
	}
	for {
		select {
		case <-dispatcher.queue:
			dispatcher.dropped.Add(1)
		default:
			return
		}
	}
}
