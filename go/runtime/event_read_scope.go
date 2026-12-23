package runtime

import (
	"context"
	"fmt"
)

// EventCallerFactory creates a fresh Caller for the principal of an event
// subscription each time an event is evaluated, so every event is judged under
// the principal's current actor and policy.
type EventCallerFactory[P, A any] struct {
	app       *App[P, A]
	principal P
	context   context.Context
}

// NewEventCallerFactory snapshots caller's principal with Config.SnapshotPrincipal
// and binds the factory to ctx, the subscription's lifetime. It fails when ctx is
// done or the principal cannot be snapshotted. It is called by generated code;
// applications do not call it directly.
func NewEventCallerFactory[P, A any](ctx context.Context, caller *Caller[P, A]) (EventCallerFactory[P, A], error) {
	if ctx == nil || caller == nil || caller.app == nil || caller.execution == 0 {
		return EventCallerFactory[P, A]{}, fmt.Errorf("event execution requires an authorized caller and context")
	}
	if err := ctx.Err(); err != nil {
		return EventCallerFactory[P, A]{}, err
	}
	principal, err := snapshotEventPrincipal(caller.principal, caller.app.snapshotPrincipal)
	if err != nil {
		return EventCallerFactory[P, A]{}, err
	}
	return EventCallerFactory[P, A]{app: caller.app, principal: principal, context: ctx}, nil
}

// ForEvent resolves the stored principal again through ForPrincipal and returns
// the resulting Caller. It fails when ctx or the subscription context is done, or
// when resolution fails.
func (factory EventCallerFactory[P, A]) ForEvent(ctx context.Context) (*Caller[P, A], error) {
	if ctx == nil || factory.app == nil || factory.context == nil {
		return nil, fmt.Errorf("event execution requires an application and context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := factory.context.Err(); err != nil {
		return nil, err
	}
	current, release := subscriptionCheckContext(ctx, factory.context)
	defer release()
	if err := current.Err(); err != nil {
		return nil, err
	}
	return factory.app.ForPrincipal(current, factory.principal)
}
