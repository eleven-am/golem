package sqlite

import (
	"context"

	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
)

func (coordinator *eventCoordinator) SnapshotUndelivered(ctx context.Context) ([]eventprovider.OutstandingDelivery, error) {
	return eventprovider.ReadOutstandingDeliveries(ctx, coordinator.database, `"main"."_golem_outbox"`, `"main"."_golem_outbox_delivery"`)
}
