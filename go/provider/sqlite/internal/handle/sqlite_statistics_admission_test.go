package handle

import (
	"context"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
)

func TestSQLiteStatisticsWaitsForWriterAdmissionAndCancelsAtShutdown(t *testing.T) {
	refreshCalled := make(chan struct{}, 1)
	withSQLiteStatisticsSchedule(t, time.Millisecond, func(context.Context, *sqlx.DB) error {
		select {
		case refreshCalled <- struct{}{}:
		default:
		}
		return nil
	})
	state := &sqliteSession{}
	release, err := state.AcquireMutationWriter(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	state.maintainSQLiteStatistics(sqliteStatisticsInterval)
	t.Cleanup(func() {
		state.maintenanceCancel()
		<-state.maintenanceDone
	})

	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-refreshCalled:
			t.Fatal("periodic refresh reached the database before writer admission")
		case <-timeout.C:
			t.Fatal("periodic refresh did not enter the writer queue")
		case <-tick.C:
			state.writerAdmission.mu.Lock()
			waiting := state.writerAdmission.waiters.Len()
			state.writerAdmission.mu.Unlock()
			if waiting != 1 {
				continue
			}
		}
		break
	}

	state.maintenanceCancel()
	select {
	case <-state.maintenanceDone:
	case <-timeout.C:
		t.Fatal("periodic refresh did not stop while waiting for writer admission")
	}
	state.writerAdmission.mu.Lock()
	waiting := state.writerAdmission.waiters.Len()
	state.writerAdmission.mu.Unlock()
	if waiting != 0 {
		t.Fatalf("shutdown left %d refresh waiters", waiting)
	}
	select {
	case <-refreshCalled:
		t.Fatal("canceled refresh reached the database")
	default:
	}
}
