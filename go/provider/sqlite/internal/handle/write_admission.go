package handle

import (
	"container/list"
	"context"
	"sync"
)

// writeAdmission hands each waiter ownership in arrival order. Only admitted
// writers proceed to a database/sql connection checkout.
type writeAdmission struct {
	mu      sync.Mutex
	held    bool
	waiters list.List
}

func (admission *writeAdmission) acquire(ctx context.Context) (func(), error) {
	admission.mu.Lock()
	if err := ctx.Err(); err != nil {
		admission.mu.Unlock()
		return nil, err
	}
	if !admission.held {
		admission.held = true
		admission.mu.Unlock()
		return sync.OnceFunc(admission.release), nil
	}
	ready := make(chan struct{})
	waiter := admission.waiters.PushBack(ready)
	admission.mu.Unlock()

	select {
	case <-ready:
	case <-ctx.Done():
	}
	admission.mu.Lock()
	defer admission.mu.Unlock()
	select {
	case <-ready:
		if err := ctx.Err(); err != nil {
			admission.advance()
			return nil, err
		}
		return sync.OnceFunc(admission.release), nil
	default:
		admission.waiters.Remove(waiter)
		return nil, ctx.Err()
	}
}

func (admission *writeAdmission) release() {
	admission.mu.Lock()
	defer admission.mu.Unlock()
	admission.advance()
}

// advance runs under mu and transfers the held slot directly to the oldest
// waiter, preventing a new arrival from passing it.
func (admission *writeAdmission) advance() {
	first := admission.waiters.Front()
	if first == nil {
		admission.held = false
		return
	}
	close(admission.waiters.Remove(first).(chan struct{}))
}
