package runtime

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/commitreport"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
	"github.com/jmoiron/sqlx"
)

type atomicityConnection struct {
	commitErr error
	closeErr  error
	commits   int
	closes    int
}

func (connection *atomicityConnection) ExecContext(_ context.Context, statement string, _ ...any) (sql.Result, error) {
	if strings.TrimSpace(statement) == "COMMIT" {
		connection.commits++
		return nil, connection.commitErr
	}
	return nil, nil
}

func (connection *atomicityConnection) Close() error {
	connection.closes++
	return connection.closeErr
}

func TestSQLiteCommittedMutationDoesNotReportCloseFailure(t *testing.T) {
	closeFailure := errors.New("injected close failure")
	connection := &atomicityConnection{closeErr: closeFailure}
	committed := 0
	if err := commitSQLiteImmediate(context.Background(), connection, func() { committed++ }, testproviders.SQLite()); err != nil {
		t.Fatalf("durable COMMIT must remain successful after Close failure: %v", err)
	}
	if connection.commits != 1 || connection.closes != 1 || committed != 1 {
		t.Fatalf("unexpected finalization counts: commits=%d closes=%d callbacks=%d", connection.commits, connection.closes, committed)
	}
}

func TestSQLiteCommitFailureRemainsAnErrorAndDoesNotRunCommittedWork(t *testing.T) {
	commitFailure := errors.New("injected commit failure")
	connection := &atomicityConnection{commitErr: commitFailure}
	committed := 0
	err := commitSQLiteImmediate(context.Background(), connection, func() { committed++ }, testproviders.SQLite())
	if !errors.Is(err, commitFailure) {
		t.Fatalf("expected injected COMMIT failure, got %v", err)
	}
	if connection.commits != 1 || connection.closes != 0 || committed != 0 {
		t.Fatalf("unexpected failed-finalization counts: commits=%d closes=%d callbacks=%d", connection.commits, connection.closes, committed)
	}
}

func TestSQLiteImmediateCommitFailureReleasesWriterAndReportsUnknown(t *testing.T) {
	database, faults := openMutationBoundarySQLite(t)
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	ctx, report := commitreport.Install(t.Context())
	if _, err := database.ExecContext(ctx, "CREATE TABLE commit_probe (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	gate := &sqliteImmediateAdmissionFixture{writer: make(chan struct{}, 1)}
	first, err := beginAdmittedSQLiteImmediate(ctx, database, mutationTransactionAdmission{sqlite: gate})
	if err != nil {
		t.Fatal(err)
	}
	defer first.rollback(ctx)
	if _, err := first.connection.ExecContext(ctx, "INSERT INTO commit_probe (id) VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	faults.failSQLiteCommit.Store(true)
	if err := first.commit(ctx, testproviders.SQLite()); !errors.Is(err, errMutationBoundaryCommit) {
		t.Fatalf("COMMIT = %v, want the injected failure", err)
	}
	if state, ok := report.State(); !ok || state != "UNKNOWN" {
		t.Fatalf("commit report = %q, present=%t", state, ok)
	}

	nextContext, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	next, err := beginAdmittedSQLiteImmediate(nextContext, database, mutationTransactionAdmission{sqlite: gate})
	if err != nil {
		t.Fatalf("next writer could not acquire admission and the only connection: %v", err)
	}
	defer next.rollback(ctx)
	var count int
	if err := next.connection.GetContext(nextContext, &count, "SELECT COUNT(*) FROM commit_probe"); err != nil || count != 0 {
		t.Fatalf("row from discarded connection persisted: count=%d, error=%v", count, err)
	}
	if _, err := next.connection.ExecContext(nextContext, "INSERT INTO commit_probe (id) VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	if err := next.commit(nextContext, testproviders.SQLite()); err != nil {
		t.Fatalf("next writer COMMIT = %v", err)
	}
}

func TestSQLiteWriteGenerationRefusalReleasesBothTransactionBoundaries(t *testing.T) {
	database, _ := openMutationBoundarySQLite(t)
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	gate := &sqliteImmediateAdmissionFixture{writer: make(chan struct{}, 1)}
	checks := 0
	admission := mutationTransactionAdmission{sqlite: gate, sqliteGeneration: func(context.Context, sqlx.QueryerContext) error {
		checks++
		return semanticruntime.ErrStaleGeneration
	}}
	if _, err := beginAdmittedMutationTransaction(ctx, database, mutationTransactionPlan{valid: true}, admission); !errors.Is(err, semanticruntime.ErrStaleGeneration) {
		t.Fatalf("outer transaction begin = %v", err)
	}
	if _, err := beginAdmittedSQLiteImmediate(ctx, database, admission); !errors.Is(err, semanticruntime.ErrStaleGeneration) {
		t.Fatalf("immediate transaction begin = %v", err)
	}
	if checks != 2 {
		t.Fatalf("generation check ran %d times, want two", checks)
	}
	next, err := beginAdmittedSQLiteImmediate(ctx, database, mutationTransactionAdmission{sqlite: gate})
	if err != nil {
		t.Fatalf("refusal left the only connection or admission held: %v", err)
	}
	if err := next.rollback(ctx); err != nil {
		t.Fatal(err)
	}
}

type savepointFailpoint struct {
	errors      []error
	contextErrs []error
	statements  []string
}

func (failpoint *savepointFailpoint) ExecContext(ctx context.Context, statement string, _ ...any) (sql.Result, error) {
	failpoint.contextErrs = append(failpoint.contextErrs, ctx.Err())
	failpoint.statements = append(failpoint.statements, statement)
	index := len(failpoint.statements) - 1
	if index < len(failpoint.errors) {
		return nil, failpoint.errors[index]
	}
	return nil, nil
}

func TestNestedSavepointRollbackUsesNonCanceledContext(t *testing.T) {
	limits, err := normalizeMutationLimits(MutationLimits{})
	if err != nil {
		t.Fatal(err)
	}
	state, err := newMutationState(limits, [16]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	scope, err := state.beginScope(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	executor := &savepointFailpoint{}
	if err := rollbackNestedSavepoint(ctx, executor, `"golem_nested_1"`, scope, state); err != nil {
		t.Fatalf("rollback with detached cancellation failed: %v", err)
	}
	if len(executor.contextErrs) != 2 || executor.contextErrs[0] != nil || executor.contextErrs[1] != nil {
		t.Fatalf("savepoint recovery inherited canceled context: %#v", executor.contextErrs)
	}
}

func TestNestedSavepointRecoveryFailurePoisonsOuterMutation(t *testing.T) {
	limits, err := normalizeMutationLimits(MutationLimits{})
	if err != nil {
		t.Fatal(err)
	}
	state, err := newMutationState(limits, [16]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	scope, err := state.beginScope(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected rollback failure")
	executor := &savepointFailpoint{errors: []error{injected, nil}}
	err = rollbackNestedSavepoint(context.Background(), executor, `"golem_nested_2"`, scope, state)
	if !errors.Is(err, injected) {
		t.Fatalf("expected injected savepoint failure, got %v", err)
	}
	state.mu.Lock()
	failure := state.failure
	state.mu.Unlock()
	if !errors.Is(failure, injected) {
		t.Fatalf("outer mutation was not poisoned: %v", failure)
	}
}
