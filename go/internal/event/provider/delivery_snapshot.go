package provider

import (
	"context"

	"github.com/jmoiron/sqlx"
)

// DeliverySnapshot reads the outstanding causations committed at one database
// snapshot. It includes facts that have not yet been claimed by a publisher.
type DeliverySnapshot interface {
	SnapshotUndelivered(context.Context) ([]OutstandingDelivery, error)
}

// OutstandingDelivery contains only the state needed by a delivery waiter.
type OutstandingDelivery struct {
	CausationID string `db:"causation_id"`
	Status      Status `db:"status"`
	FailureCode string `db:"failure_code"`
}

// ReadOutstandingDeliveries reads a snapshot using provider-qualified table names.
func ReadOutstandingDeliveries(ctx context.Context, queryer sqlx.QueryerContext, outbox, delivery string) ([]OutstandingDelivery, error) {
	query := `SELECT DISTINCT f."causation_id", COALESCE(d."status", 'pending') AS "status",
		COALESCE(d."last_failure_code", '') AS "failure_code"
		FROM ` + outbox + ` AS f LEFT JOIN ` + delivery + ` AS d ON d."causation_id" = f."causation_id"
		WHERE d."status" IS NULL OR d."status" <> 'delivered'
		ORDER BY f."causation_id"`
	var outstanding []OutstandingDelivery
	if err := sqlx.SelectContext(ctx, queryer, &outstanding, query); err != nil {
		return nil, err
	}
	return outstanding, nil
}
