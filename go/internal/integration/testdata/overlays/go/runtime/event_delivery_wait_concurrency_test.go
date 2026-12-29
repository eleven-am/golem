package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
)

func TestDeliveryWaitIgnoresLaterConcurrentBlockedAndRetiredCausations(t *testing.T) {
	for _, status := range []eventprovider.Status{eventprovider.StatusBlocked, eventprovider.StatusRetired} {
		t.Run(string(status), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			inspecting := make(chan struct{})
			acknowledged := make(chan struct{})
			coordinator := &deliveryWaitCoordinator{
				outstanding: []eventprovider.OutstandingDelivery{{CausationID: firstDeliveryID, Status: eventprovider.StatusPending}},
			}
			coordinator.inspect = func(ctx context.Context, id string) (eventprovider.Delivery, error) {
				if id != firstDeliveryID {
					return eventprovider.Delivery{}, errors.New("later causation unexpectedly joined the wait")
				}
				close(inspecting)
				select {
				case <-ctx.Done():
					return eventprovider.Delivery{}, ctx.Err()
				case <-acknowledged:
					return eventprovider.Delivery{CausationID: id, Status: eventprovider.StatusDelivered}, nil
				}
			}
			app := &App[struct{}, struct{}]{eventDelivery: coordinator}
			wait := make(chan error, 1)
			go func() { wait <- app.WaitForEventDelivery(ctx) }()
			select {
			case <-inspecting:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			coordinator.outstanding = []eventprovider.OutstandingDelivery{
				{CausationID: laterDeliveryID, Status: status, FailureCode: "schema-unavailable"},
			}
			close(acknowledged)
			if err := <-wait; err != nil {
				t.Fatalf("later terminal delivery affected initial snapshot: %v", err)
			}
			var held *events.DeliveryWaitError
			id, err := parseEventCausation(laterDeliveryID)
			if err != nil {
				t.Fatal(err)
			}
			err = app.WaitForEventDelivery(ctx)
			if !errors.As(err, &held) || held.CausationID != id || held.Status != events.DeliveryStatus(status) || held.FailureCode != "schema-unavailable" {
				t.Fatalf("next wait did not report captured terminal status: %v", err)
			}
		})
	}
}
