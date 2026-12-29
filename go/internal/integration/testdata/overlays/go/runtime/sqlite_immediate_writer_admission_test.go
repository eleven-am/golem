package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/jmoiron/sqlx"
)

func TestSQLiteStandaloneImmediateMutationsWaitBeforePoolCheckout(t *testing.T) {
	t.Run("batch", func(t *testing.T) {
		f := newMutationResultFixture(t)
		caller := mustMutationResultCaller(t, f)
		gate := &sqliteImmediateAdmissionFixture{Operations: f.app.backend, writer: make(chan struct{}, 1)}
		f.app.writerAdmission = gate
		assertSQLiteImmediateWait(t, f.app.database, gate, func(ctx context.Context) error {
			_, err := CallerUpdateMany(ctx, caller, f.postDescriptor, f.title.Eq("missing"), f.updateManyTitle("updated"))
			return err
		})
	})
	t.Run("upsert", func(t *testing.T) {
		f := newMutationResultFixture(t)
		gate := &sqliteImmediateAdmissionFixture{Operations: f.app.backend, writer: make(chan struct{}, 1)}
		f.app.writerAdmission = gate
		assertSQLiteImmediateWait(t, f.app.database, gate, func(ctx context.Context) error {
			_, err := SystemUpsert(ctx, f.app.System(), f.postDescriptor, f.target(70),
				f.createPost(70, golem.UUID{15: 1}, "created"), f.updateTitle("updated"))
			return err
		})
	})
	t.Run("nested", func(t *testing.T) {
		f := newGraphMutationFixture(t, schematest.NewSubscribedGraph(t), golem.ModelID{})
		gate := &sqliteImmediateAdmissionFixture{Operations: f.app.backend, writer: make(chan struct{}, 1)}
		f.app.writerAdmission = gate
		assertSQLiteImmediateWait(t, f.app.database, gate, func(ctx context.Context) error {
			_, err := SystemCreate(ctx, f.app.System(), f.userDescriptor, f.deepCreate(1, 2, 3))
			return err
		})
	})
}

// These legacy mutation fixtures adopt an instrumentable SQL pool. Supply the
// same optional admission seam the verified SQLite handle implements.
type sqliteImmediateAdmissionFixture struct {
	providerhandle.Operations
	writer chan struct{}
}

func (fixture *sqliteImmediateAdmissionFixture) AcquireMutationWriter(ctx context.Context) (func(), error) {
	select {
	case fixture.writer <- struct{}{}:
		return func() { <-fixture.writer }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func assertSQLiteImmediateWait(t *testing.T, database *sqlx.DB, admission *sqliteImmediateAdmissionFixture, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	database.SetMaxOpenConns(1)
	release, err := admission.AcquireMutationWriter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := database.Connx(ctx)
	if err != nil {
		release()
		t.Fatal(err)
	}
	before := database.Stats().WaitCount
	blocked, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	err = run(blocked)
	stop()
	after := database.Stats().WaitCount
	_ = connection.Close()
	release()
	if !errors.Is(err, context.DeadlineExceeded) || before != after {
		t.Errorf("blocked mutation error=%v pool wait count before=%d after=%d", err, before, after)
	}
	if err := run(ctx); err != nil {
		t.Fatalf("mutation after release: %v", err)
	}
}
