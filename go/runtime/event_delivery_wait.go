package runtime

import (
	"context"
	"time"

	"github.com/eleven-am/golem/go/events"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
)

const eventDeliveryPollInterval = 50 * time.Millisecond

// WaitForEventDelivery waits for the outbox causations already committed when
// the database snapshot is taken. It returns after publication is acknowledged
// by the outbox, independently of whether subscribers have consumed the events.
// The caller supplies a deadline or cancellation and runs the publisher separately.
// Blocked and retired deliveries return an events.DeliveryWaitError. If delivery
// state becomes unavailable before acknowledgement is observed, the wait fails.
func (app *App[P, A]) WaitForEventDelivery(ctx context.Context) error {
	if ctx == nil || app == nil {
		return events.Failure(events.CodeEventConfig)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	snapshot, ok := app.eventDelivery.(eventprovider.DeliverySnapshot)
	if !ok {
		return events.Failure(events.CodeEventConfig)
	}
	outstanding, err := snapshot.SnapshotUndelivered(ctx)
	if err != nil {
		return eventDeliveryInspectionFailure(ctx)
	}
	return waitForEventDeliveries(ctx, app.eventDelivery, outstanding)
}

func waitForEventDeliveries(ctx context.Context, coordinator eventprovider.Coordinator, outstanding []eventprovider.OutstandingDelivery) error {
	pending := make([]string, 0, len(outstanding))
	for _, delivery := range outstanding {
		switch delivery.Status {
		case eventprovider.StatusPending, eventprovider.StatusLeased:
			pending = append(pending, delivery.CausationID)
		case eventprovider.StatusBlocked, eventprovider.StatusRetired:
			return eventDeliveryWaitFailure(delivery.CausationID, delivery.Status, delivery.FailureCode)
		default:
			return events.Failure(events.CodeEventSourceClosed)
		}
	}
	for len(pending) > 0 {
		remaining := pending[:0]
		for _, id := range pending {
			state, err := coordinator.Inspect(ctx, id)
			if err != nil || state.CausationID != id {
				return eventDeliveryInspectionFailure(ctx)
			}
			switch state.Status {
			case eventprovider.StatusDelivered:
			case eventprovider.StatusPending, eventprovider.StatusLeased:
				remaining = append(remaining, id)
			case eventprovider.StatusBlocked, eventprovider.StatusRetired:
				return eventDeliveryWaitFailure(id, state.Status, state.LastFailureCode)
			default:
				return events.Failure(events.CodeEventSourceClosed)
			}
		}
		pending = remaining
		if len(pending) != 0 {
			timer := time.NewTimer(eventDeliveryPollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return ctx.Err()
}

func eventDeliveryInspectionFailure(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return events.Failure(events.CodeEventSourceClosed)
}

func eventDeliveryWaitFailure(id string, status eventprovider.Status, code string) error {
	causation, err := parseEventCausation(id)
	if err != nil || eventprovider.ValidateFailureCode(code, false) != nil {
		return events.Failure(events.CodeEventSourceClosed)
	}
	return &events.DeliveryWaitError{CausationID: causation, Status: events.DeliveryStatus(status), FailureCode: events.DeliveryFailureCode(code)}
}
