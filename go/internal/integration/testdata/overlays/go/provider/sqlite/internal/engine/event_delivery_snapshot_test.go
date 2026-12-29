package sqlite

import (
	"context"
	"testing"
	"time"

	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
)

func TestSQLiteSnapshotUndeliveredIncludesUnclaimedAndTerminalFacts(t *testing.T) {
	ctx := context.Background()
	provider := New()
	database := openEventDeliveryFixture(t, provider)
	coordinator, err := provider.EventCoordinator(database)
	if err != nil {
		t.Fatal(err)
	}
	waiter := coordinator.(eventprovider.DeliverySnapshot)
	delivered, retired, unclaimed := deliveryUUID(1), deliveryUUID(2), deliveryUUID(3)
	insertDeliveryFact(t, database, delivered, deliveryUUID(11), 1, 10)
	insertDeliveryFact(t, database, retired, deliveryUUID(12), 1, 20)
	leases, err := coordinator.Claim(ctx, eventprovider.ClaimOptions{Groups: 2, LeaseDuration: time.Second})
	if err != nil || len(leases) != 2 {
		t.Fatalf("claim = %#v, %v", leases, err)
	}
	for _, lease := range leases {
		id, token := lease.Delivery.CausationID, lease.Delivery.LeaseToken
		switch id {
		case delivered:
			if updated, err := coordinator.Acknowledge(ctx, id, token); err != nil || !updated {
				t.Fatalf("acknowledge = %v, %v", updated, err)
			}
		case retired:
			if updated, err := coordinator.Block(ctx, id, token, "format-retired"); err != nil || !updated {
				t.Fatalf("block = %v, %v", updated, err)
			}
			if updated, err := coordinator.Retire(ctx, id); err != nil || !updated {
				t.Fatalf("retire = %v, %v", updated, err)
			}
		}
	}
	insertDeliveryFact(t, database, unclaimed, deliveryUUID(13), 1, 30)
	insertDeliveryFact(t, database, unclaimed, deliveryUUID(14), 2, 31)
	snapshot, err := waiter.SnapshotUndelivered(ctx)
	if err != nil || len(snapshot) != 2 ||
		snapshot[0] != (eventprovider.OutstandingDelivery{CausationID: retired, Status: eventprovider.StatusRetired, FailureCode: "format-retired"}) ||
		snapshot[1] != (eventprovider.OutstandingDelivery{CausationID: unclaimed, Status: eventprovider.StatusPending}) {
		t.Fatalf("snapshot = %#v, %v", snapshot, err)
	}
}
