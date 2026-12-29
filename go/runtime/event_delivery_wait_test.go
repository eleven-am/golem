package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
)

const (
	firstDeliveryID = "00000000-0000-0000-0000-000000000001"
	laterDeliveryID = "00000000-0000-0000-0000-000000000002"
)

type deliveryWaitCoordinator struct {
	eventprovider.Coordinator
	outstanding []eventprovider.OutstandingDelivery
	snapshots   int
	inspect     func(context.Context, string) (eventprovider.Delivery, error)
}

func (coordinator *deliveryWaitCoordinator) SnapshotUndelivered(context.Context) ([]eventprovider.OutstandingDelivery, error) {
	coordinator.snapshots++
	return coordinator.outstanding, nil
}

func (coordinator *deliveryWaitCoordinator) Inspect(ctx context.Context, id string) (eventprovider.Delivery, error) {
	return coordinator.inspect(ctx, id)
}

func TestWaitForEventDeliveryUsesOnlyTheInitialSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	coordinator := &deliveryWaitCoordinator{
		outstanding: []eventprovider.OutstandingDelivery{{CausationID: firstDeliveryID, Status: eventprovider.StatusPending}},
	}
	coordinator.inspect = func(_ context.Context, id string) (eventprovider.Delivery, error) {
		if id == laterDeliveryID {
			t.Fatal("later delivery joined the wait")
		}
		if id != firstDeliveryID {
			t.Fatalf("unexpected causation %q", id)
		}
		calls++
		status := eventprovider.StatusPending
		if calls > 1 {
			status = eventprovider.StatusDelivered
		} else {
			coordinator.outstanding = append(coordinator.outstanding, eventprovider.OutstandingDelivery{CausationID: laterDeliveryID, Status: eventprovider.StatusPending})
		}
		return eventprovider.Delivery{CausationID: id, Status: status}, nil
	}
	app := &App[struct{}, struct{}]{eventDelivery: coordinator}
	if err := app.WaitForEventDelivery(ctx); err != nil || calls != 2 || coordinator.snapshots != 1 {
		t.Fatalf("wait result %v after %d snapshots and %d inspections", err, coordinator.snapshots, calls)
	}
}

func TestWaitForEventDeliverySurfacesBlockedAndRetiredStatus(t *testing.T) {
	for _, status := range []eventprovider.Status{eventprovider.StatusBlocked, eventprovider.StatusRetired} {
		t.Run(string(status), func(t *testing.T) {
			coordinator := &deliveryWaitCoordinator{
				outstanding: []eventprovider.OutstandingDelivery{{CausationID: firstDeliveryID, Status: eventprovider.StatusPending}},
				inspect: func(_ context.Context, id string) (eventprovider.Delivery, error) {
					return eventprovider.Delivery{CausationID: id, Status: status, LastFailureCode: "schema-unavailable"}, nil
				},
			}
			app := &App[struct{}, struct{}]{eventDelivery: coordinator}
			var held *events.DeliveryWaitError
			err := app.WaitForEventDelivery(context.Background())
			wantCausation, parseErr := parseEventCausation(firstDeliveryID)
			if parseErr != nil || !errors.As(err, &held) || held.CausationID != wantCausation || held.Status != events.DeliveryStatus(status) || held.FailureCode != "schema-unavailable" {
				t.Fatalf("wait error = %#v", err)
			}
		})
	}
}

func TestWaitForEventDeliveryPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	coordinator := &deliveryWaitCoordinator{
		outstanding: []eventprovider.OutstandingDelivery{{CausationID: firstDeliveryID, Status: eventprovider.StatusPending}},
		inspect: func(_ context.Context, id string) (eventprovider.Delivery, error) {
			cancel()
			return eventprovider.Delivery{CausationID: id, Status: eventprovider.StatusPending}, nil
		},
	}
	app := &App[struct{}, struct{}]{eventDelivery: coordinator}
	if err := app.WaitForEventDelivery(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait error = %v, want cancellation", err)
	}
}

func TestWaitForEventDeliveryCompletesAnEmptySnapshot(t *testing.T) {
	app := &App[struct{}, struct{}]{eventDelivery: &deliveryWaitCoordinator{}}
	if err := app.WaitForEventDelivery(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForEventDeliveryFailsWhenAnOutstandingCausationDisappears(t *testing.T) {
	coordinator := &deliveryWaitCoordinator{
		outstanding: []eventprovider.OutstandingDelivery{{CausationID: firstDeliveryID, Status: eventprovider.StatusPending}},
		inspect: func(context.Context, string) (eventprovider.Delivery, error) {
			return eventprovider.Delivery{}, errors.New("private provider error")
		},
	}
	app := &App[struct{}, struct{}]{eventDelivery: coordinator}
	err := app.WaitForEventDelivery(context.Background())
	if code, ok := events.CodeOf(err); !ok || code != events.CodeEventSourceClosed || err.Error() != string(events.CodeEventSourceClosed) {
		t.Fatalf("wait error = %v, want sanitized source error", err)
	}
}
