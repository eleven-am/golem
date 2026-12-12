package runtime

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/events"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	"github.com/eleven-am/golem/go/internal/mutation/rowversion"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/internal/physical"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/jmoiron/sqlx"
)

const maxDependencySnapshotBytes = 16 << 10

type dependencyVisibility struct {
	writer  [16]byte
	ready   bool
	cut     *dependencyCut
	pending []uint64
	limit   int
}

type dependencyCut struct {
	through    uint64
	inProgress []uint64
}

func (cut *dependencyCut) includes(transaction uint64) bool {
	if cut == nil || transaction == 0 || transaction > cut.through {
		return false
	}
	_, running := slices.BinarySearch(cut.inProgress, transaction)
	return !running
}

func (state *mutationState) sealDependencyCommit(ctx context.Context, executor sqlx.ExecerContext, config executionMutationConfig) error {
	if len(state.facts) == 0 || config.dependencyWriter == ([16]byte{}) {
		return nil
	}
	queryer, ok := executor.(sqlx.QueryerContext)
	if !ok {
		return fmt.Errorf("P7_DEPENDENCY_VISIBILITY: outbox transaction cannot read its commit marker")
	}
	transaction, err := reserveDependencyTransaction(ctx, queryer, config.provider)
	if err != nil {
		return err
	}
	commit := mutationfact.CommitVisibility{Writer: config.dependencyWriter, Transaction: transaction}
	for index, row := range state.facts {
		envelope, err := decodeRuntimeMutationFact(state.registry, row)
		if err != nil {
			return err
		}
		envelope, err = envelope.WithCommitVisibility(commit)
		if err != nil {
			return err
		}
		metadata, err := mutationfact.Encode(envelope)
		if err != nil {
			return err
		}
		if len(metadata) != len(row.Metadata) {
			return fmt.Errorf("P7_DEPENDENCY_VISIBILITY: commit marker changed the fact byte budget")
		}
		state.facts[index].Metadata = metadata
	}
	return nil
}

func reserveDependencyTransaction(ctx context.Context, queryer sqlx.QueryerContext, provider policyir.Provider) (uint64, error) {
	observeexec.RecordStatement(ctx)
	switch provider {
	case policyir.ProviderPostgreSQL:
		var identity string
		if err := sqlx.GetContext(ctx, queryer, &identity, `SELECT pg_catalog.pg_current_xact_id()::text`); err != nil {
			return 0, err
		}
		return strconv.ParseUint(identity, 10, 64)
	case policyir.ProviderSQLite:
		var marker int64
		if err := sqlx.GetContext(ctx, queryer, &marker, rowversion.Advance(physical.QuoteIdentifier(rowversion.AdvanceColumn()))); err != nil {
			return 0, err
		}
		if marker <= 0 {
			return 0, fmt.Errorf("P7_DEPENDENCY_VISIBILITY: SQLite counter is not positive after advancement")
		}
		return uint64(marker), nil
	default:
		return 0, fmt.Errorf("P7_DEPENDENCY_VISIBILITY: unsupported provider")
	}
}

func captureDependencyCut(ctx context.Context, queryer sqlx.QueryerContext, provider policyir.Provider) (*dependencyCut, error) {
	observeexec.RecordStatement(ctx)
	switch provider {
	case policyir.ProviderPostgreSQL:
		var snapshot string
		if err := sqlx.GetContext(ctx, queryer, &snapshot, `SELECT pg_catalog.pg_current_snapshot()::text`); err != nil {
			return nil, err
		}
		return parseDependencySnapshot(snapshot)
	case policyir.ProviderSQLite:
		var marker int64
		query := "SELECT " + physical.QuoteIdentifier(rowversion.AdvanceColumn()) + " FROM " + physical.QuoteIdentifier(physical.RowVersionObject)
		if err := sqlx.GetContext(ctx, queryer, &marker, query); err != nil {
			return nil, err
		}
		if marker < 0 {
			return nil, fmt.Errorf("P7_DEPENDENCY_VISIBILITY: SQLite counter is negative")
		}
		return &dependencyCut{through: uint64(marker)}, nil
	default:
		return nil, fmt.Errorf("P7_DEPENDENCY_VISIBILITY: unsupported provider")
	}
}

func parseDependencySnapshot(snapshot string) (*dependencyCut, error) {
	if len(snapshot) > maxDependencySnapshotBytes {
		return nil, nil
	}
	minimum, rest, lowerPresent := strings.Cut(snapshot, ":")
	maximum, active, upperPresent := strings.Cut(rest, ":")
	lower, lowerErr := strconv.ParseUint(minimum, 10, 64)
	upper, upperErr := strconv.ParseUint(maximum, 10, 64)
	if !lowerPresent || !upperPresent || lowerErr != nil || upperErr != nil || lower == 0 || upper < lower {
		return nil, fmt.Errorf("P7_DEPENDENCY_VISIBILITY: malformed PostgreSQL snapshot")
	}
	cut := &dependencyCut{through: upper - 1}
	if active == "" {
		return cut, nil
	}
	for _, entry := range strings.Split(active, ",") {
		transaction, err := strconv.ParseUint(entry, 10, 64)
		if err != nil || transaction < lower || transaction >= upper {
			return nil, fmt.Errorf("P7_DEPENDENCY_VISIBILITY: malformed active PostgreSQL transaction")
		}
		cut.inProgress = append(cut.inProgress, transaction)
	}
	slices.Sort(cut.inProgress)
	return cut, nil
}

func (dependents *eventDependents) tracksCommit(commit mutationfact.CommitVisibility) bool {
	return dependents.visibility != nil && commit.Writer == dependents.visibility.writer && commit.Transaction != 0
}

func (dependents *eventDependents) resyncDependency(commit mutationfact.CommitVisibility) {
	if dependents.tracksCommit(commit) {
		dependents.mu.Lock()
		visibility := dependents.visibility
		if !visibility.ready && len(visibility.pending) < visibility.limit {
			visibility.pending = append(visibility.pending, commit.Transaction)
			dependents.mu.Unlock()
			return
		}
		visible := visibility.ready && visibility.cut.includes(commit.Transaction)
		dependents.mu.Unlock()
		if visible {
			return
		}
	}
	dependents.end(dependencyChangedFailure())
}

func (dependents *eventDependents) establishDependencyCut(cut *dependencyCut) {
	dependents.mu.Lock()
	visibility := dependents.visibility
	visibility.ready, visibility.cut = true, cut
	pending := visibility.pending
	visibility.pending = nil
	for _, transaction := range pending {
		if dependents.pending == nil && !cut.includes(transaction) {
			dependents.pending = dependencyChangedFailure()
			break
		}
	}
	dependents.mu.Unlock()
}

func dependencyChangedFailure() error {
	return events.FailureWithReason(events.CodeSubscriptionResync, events.ReasonDependencyChanged, "")
}
