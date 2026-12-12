package runtime

import (
	"context"
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/commitreport"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/jmoiron/sqlx"
)

const mutationCleanupTimeout = 5 * time.Second

func execMutationCleanup(ctx context.Context, executor sqlx.ExecerContext, statements ...string) error {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	cleanup, cancel := context.WithTimeout(base, mutationCleanupTimeout)
	defer cancel()
	failures := make([]error, 0, len(statements))
	for _, statement := range statements {
		_, err := executor.ExecContext(cleanup, statement)
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

type mutationState struct {
	mu sync.Mutex

	limits     normalizedMutationLimits
	causation  mutationfact.CausationID
	ordinal    uint32
	touched    int
	bytes      int
	dirty      bool
	flushed    bool
	finished   bool
	failure    error
	facts      []mutationfact.OutboxRow
	factEpoch  uint64
	marks      []semanticMark
	markIndex  map[semanticMarkIdentity]struct{}
	after      []mutationAfterCommit
	invalidate func()
	observer   events.Observer

	binding      *executionBinding
	registry     *schema.Registry
	open         map[*heldWrite][]*mutationScope
	factOwners   []*mutationScope
	touches      []mutationTouch
	markOwners   map[semanticMarkIdentity][]*mutationScope
	failures     []mutationFailure
	history      []mutationHistoryTransition
	historyBytes int
	historyEpoch uint64
	historySeal  *mutationHistorySeal
}

type mutationTouch struct {
	owner *mutationScope
	rows  int
}

type mutationFailure struct {
	owner *mutationScope
	cause error
}

type mutationAfterCommit struct {
	operation golem.HookOperation
	model     golem.ModelID
	invoke    func(context.Context) error
	owner     *mutationScope
}

type mutationScope struct {
	state      *mutationState
	owner      *heldWrite
	parent     *mutationScope
	dirty      bool
	rolledBack bool
	closed     bool
	lockMark   int
}

func (scope *mutationScope) contains(owner *mutationScope) bool {
	for current := owner; current != nil; current = current.parent {
		if current == scope {
			return true
		}
	}
	return false
}

func (state *mutationState) currentScope(ctx context.Context) *mutationScope {
	for node := heldWriteFor(ctx, state.binding); node != nil; node = node.owner {
		if stack := state.open[node]; len(stack) != 0 {
			return stack[len(stack)-1]
		}
	}
	if stack := state.open[nil]; len(stack) != 0 {
		return stack[len(stack)-1]
	}
	return nil
}

func (state *mutationState) closeScope(scope *mutationScope) error {
	stack := state.open[scope.owner]
	if len(stack) == 0 || stack[len(stack)-1] != scope {
		return fmt.Errorf("P4_MUTATION_STATE: mutation scope closed out of order")
	}
	if len(stack) == 1 {
		delete(state.open, scope.owner)
	} else {
		state.open[scope.owner] = stack[:len(stack)-1]
	}
	scope.closed = true
	return nil
}

func newMutationState(limits normalizedMutationLimits, causation mutationfact.CausationID) (*mutationState, error) {
	if causation == (mutationfact.CausationID{}) {
		if _, err := cryptorand.Read(causation[:]); err != nil {
			return nil, fmt.Errorf("P4_MUTATION_STATE: create causation identity: %w", err)
		}
		causation[6] = causation[6]&0x0f | 0x40
		causation[8] = causation[8]&0x3f | 0x80
	}
	return &mutationState{limits: limits, causation: causation}, nil
}

func (state *mutationState) beginScope(ctx context.Context) (*mutationScope, error) {
	if state == nil {
		return nil, fmt.Errorf("P4_MUTATION_STATE: transaction state is unavailable")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return nil, fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	scope := &mutationScope{state: state, owner: heldWriteFor(ctx, state.binding), parent: state.currentScope(ctx), dirty: state.dirty, lockMark: state.binding.rowLocks().Mark()}
	if state.open == nil {
		state.open = make(map[*heldWrite][]*mutationScope)
	}
	state.open[scope.owner] = append(state.open[scope.owner], scope)
	return scope, nil
}

func (scope *mutationScope) release() error {
	if scope == nil || scope.state == nil || scope.closed {
		return fmt.Errorf("P4_MUTATION_STATE: mutation scope is unavailable")
	}
	scope.state.mu.Lock()
	defer scope.state.mu.Unlock()
	return scope.state.closeScope(scope)
}

func (scope *mutationScope) rollback() error {
	if scope == nil || scope.state == nil || scope.closed {
		return fmt.Errorf("P4_MUTATION_STATE: mutation scope is unavailable")
	}
	state := scope.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	if err := state.closeScope(scope); err != nil {
		return err
	}
	scope.rolledBack = true
	state.binding.rowLocks().RollbackTo(scope.lockMark)
	dirty := scope.dirty
	touches := state.touches[:0]
	state.touched = 0
	for _, touch := range state.touches {
		if scope.contains(touch.owner) {
			continue
		}
		touches = append(touches, touch)
		state.touched += touch.rows
		dirty = dirty || touch.rows != 0
	}
	state.touches = touches
	if err := state.removeFacts(scope); err != nil {
		state.failures = append(state.failures, mutationFailure{cause: err})
	}
	dirty = dirty || len(state.facts) != 0
	state.removeMarks(scope)
	state.removeHistory(scope)
	after := state.after[:0]
	for _, work := range state.after {
		if !scope.contains(work.owner) {
			after = append(after, work)
		}
	}
	state.after = after
	failures := state.failures[:0]
	for _, failure := range state.failures {
		if !scope.contains(failure.owner) {
			failures = append(failures, failure)
		}
	}
	state.failures = failures
	state.failure = nil
	if len(failures) != 0 {
		state.failure = failures[0].cause
	}
	state.dirty = dirty
	return nil
}

func (state *mutationState) removeFacts(scope *mutationScope) error {
	facts := make([]mutationfact.OutboxRow, 0, len(state.facts))
	owners := make([]*mutationScope, 0, len(state.factOwners))
	var gap error
	for index, row := range state.facts {
		if scope.contains(state.factOwners[index]) {
			continue
		}
		if row.TransactionOrdinal != int64(len(facts))+1 && gap == nil {
			renumbered, err := state.renumberFact(row, uint32(len(facts))+1)
			if err != nil {
				gap = err
			} else {
				row = renumbered
			}
		}
		facts = append(facts, row)
		owners = append(owners, state.factOwners[index])
	}
	state.facts, state.factOwners = facts, owners
	state.factEpoch++
	state.ordinal = uint32(len(facts))
	state.bytes = 0
	for _, row := range facts {
		state.bytes += row.EncodedBytes()
	}
	return gap
}

func (state *mutationState) renumberFact(row mutationfact.OutboxRow, ordinal uint32) (mutationfact.OutboxRow, error) {
	if state.registry == nil {
		return row, fmt.Errorf("P4_MUTATION_STATE: a rolled-back scope left a fact ordinal gap")
	}
	envelope, err := decodeRuntimeMutationFact(state.registry, row)
	if err != nil {
		return row, err
	}
	envelope, err = envelope.WithTransactionOrdinal(ordinal)
	if err != nil {
		return row, err
	}
	metadata, err := mutationfact.Encode(envelope)
	if err != nil {
		return row, err
	}
	row.TransactionOrdinal = int64(ordinal)
	row.Metadata = metadata
	return row, nil
}

// markSemantic records that one semantic-indexed record was written inside this
// transaction. Marks are deduplicated per transaction, so a row rewritten many
// times still costs one shadow-state row and the buffer never emits more than
// one drain job per index.
func (state *mutationState) markSemantic(ctx context.Context, model golem.ModelID, key string, identity []any) error {
	if state == nil || model == (golem.ModelID{}) || key == "" || len(identity) == 0 {
		return fmt.Errorf("P9_SEMANTIC_MARK: semantic mark is incomplete")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	identifier := semanticMarkIdentity{model: model, key: key}
	owner := state.currentScope(ctx)
	if state.markOwners == nil {
		state.markOwners = make(map[semanticMarkIdentity][]*mutationScope)
	}
	if _, duplicate := state.markIndex[identifier]; duplicate {
		state.markOwners[identifier] = append(state.markOwners[identifier], owner)
		return nil
	}
	if state.markIndex == nil {
		state.markIndex = make(map[semanticMarkIdentity]struct{})
	}
	state.markIndex[identifier] = struct{}{}
	state.markOwners[identifier] = []*mutationScope{owner}
	state.marks = append(state.marks, semanticMark{model: model, key: key, identity: identity})
	return nil
}

func (state *mutationState) removeMarks(scope *mutationScope) {
	marks := state.marks[:0]
	for _, mark := range state.marks {
		identifier := semanticMarkIdentity{model: mark.model, key: mark.key}
		owners := state.markOwners[identifier][:0]
		for _, owner := range state.markOwners[identifier] {
			if !scope.contains(owner) {
				owners = append(owners, owner)
			}
		}
		if len(owners) == 0 {
			delete(state.markOwners, identifier)
			delete(state.markIndex, identifier)
			continue
		}
		state.markOwners[identifier] = owners
		marks = append(marks, mark)
	}
	state.marks = marks
}

func (state *mutationState) semanticMarks() []semanticMark {
	if state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return append([]semanticMark(nil), state.marks...)
}

func (state *mutationState) touch(ctx context.Context, rows int) error {
	if state == nil || rows < 0 {
		return fmt.Errorf("P4_MUTATION_STATE: touched row count is invalid")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	if rows > state.limits.touchedRows-state.touched {
		return &mutationLimitError{limit: golem.LimitTouchedRows, max: state.limits.touchedRows}
	}
	state.touched += rows
	state.touches = append(state.touches, mutationTouch{owner: state.currentScope(ctx), rows: rows})
	state.dirty = state.dirty || rows != 0
	return nil
}

func (state *mutationState) remainingTouched() (int, error) {
	if state == nil {
		return 0, fmt.Errorf("P4_MUTATION_STATE: transaction state is unavailable")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return 0, fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	return state.limits.touchedRows - state.touched, nil
}

// buildFact allocates the next transaction ordinal only after the exact fact
// bytes fit all execution-wide limits. Failed construction cannot leave a gap.
func (state *mutationState) buildFact(ctx context.Context, registry *schema.Registry, requirement mutationir.FactRequirement, before, after *mutationdecode.Row, recordedAt time.Time) (mutationfact.OutboxRow, error) {
	if state == nil {
		return mutationfact.OutboxRow{}, fmt.Errorf("P4_MUTATION_STATE: transaction state is unavailable")
	}
	var oversized *mutationDeleteSnapshotOversize
	defer func() {
		if oversized != nil {
			events.Observe(oversized.observer, ctx, oversized.model, oversized.action, events.ObservationDeleteSnapshotOversize, events.OutcomeSuppressed, events.SuppressionDeletionUnverifiable, 0, 0, oversized.limit, 0, int64(oversized.bytes))
		}
	}()
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return mutationfact.OutboxRow{}, fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	if len(state.facts) >= state.limits.facts {
		return mutationfact.OutboxRow{}, &mutationLimitError{limit: golem.LimitFacts, max: state.limits.facts}
	}
	if state.ordinal == ^uint32(0) {
		return mutationfact.OutboxRow{}, &mutationLimitError{limit: golem.LimitTransactionOrdinal, max: int(^uint32(0))}
	}
	ordinal := state.ordinal + 1
	event, err := newMutationEventID()
	if err != nil {
		return mutationfact.OutboxRow{}, err
	}
	eventSchema, present := requirement.EventSchema()
	if !present {
		return mutationfact.OutboxRow{}, fmt.Errorf("P7_FACT_INPUT: fact requirement carries no event schema")
	}
	version, err := factRowVersion(registry, requirement, before, after)
	if err != nil {
		return mutationfact.OutboxRow{}, err
	}
	envelope, err := mutationfact.New(registry, golem.SchemaDigest(eventSchema), event, requirement, state.causation, ordinal, version, before, after)
	if err != nil {
		return mutationfact.OutboxRow{}, err
	}
	if state.binding != nil && state.binding.mutation.dependencyEvidence {
		envelope, err = envelope.WithDependencyEvidence(registry, after)
		if err != nil {
			return mutationfact.OutboxRow{}, err
		}
	}
	row, err := envelope.OutboxRow(recordedAt)
	if err != nil {
		return mutationfact.OutboxRow{}, err
	}
	var dropped *mutationDeleteSnapshotOversize
	if limit := state.deleteSnapshotLimit(); len(row.DeleteSnapshot) > limit {
		action := golem.EventDeleted
		if envelope.Action() == mutationir.FactUpdated {
			action = golem.EventUpdated
		}
		dropped = &mutationDeleteSnapshotOversize{observer: state.observer, model: golem.ModelID(envelope.ModelID()), action: action, limit: limit, bytes: len(row.DeleteSnapshot)}
		if envelope, err = envelope.WithUnverifiableDeleteSnapshot(); err != nil {
			return mutationfact.OutboxRow{}, err
		}
		if row, err = envelope.OutboxRow(recordedAt); err != nil {
			return mutationfact.OutboxRow{}, err
		}
	}
	if row.EncodedBytes() > state.limits.outboxBytes-state.bytes {
		return mutationfact.OutboxRow{}, &mutationLimitError{limit: golem.LimitOutboxBytes, max: state.limits.outboxBytes}
	}
	oversized = dropped
	state.ordinal = ordinal
	state.bytes += row.EncodedBytes()
	state.facts = append(state.facts, cloneOutboxRow(row))
	state.factEpoch++
	state.factOwners = append(state.factOwners, state.currentScope(ctx))
	state.registry = registry
	state.dirty = true
	return cloneOutboxRow(row), nil
}

func factRowVersion(registry *schema.Registry, requirement mutationir.FactRequirement, before, after *mutationdecode.Row) (int64, error) {
	image := after
	if action, _ := requirement.Action(); action == mutationir.FactDeleted {
		image = before
	}
	if image == nil {
		return 0, fmt.Errorf("P4_FACT_INPUT: fact has no image to read the row version from")
	}
	return mutationfact.RowVersionOf(registry, *image)
}

type mutationDeleteSnapshotOversize struct {
	observer events.Observer
	model    golem.ModelID
	action   golem.EventAction
	limit    int
	bytes    int
}

func (state *mutationState) deleteSnapshotLimit() int {
	if state.limits.deleteSnapshotBytes == 0 {
		return DefaultMutationDeleteSnapshotBytes
	}
	return state.limits.deleteSnapshotBytes
}

// appendOutboxRow is the runtime integration seam for already encoded facts.
// It enforces the same causation, ordinal, count, and exact-byte invariants as
// buildFact and is intentionally private to the runtime package.
func (state *mutationState) appendOutboxRow(ctx context.Context, row mutationfact.OutboxRow) error {
	if state == nil {
		return fmt.Errorf("P4_MUTATION_STATE: transaction state is unavailable")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	wantOrdinal := state.ordinal + 1
	if row.CausationID != formatMutationUUID(state.causation) || row.TransactionOrdinal != int64(wantOrdinal) {
		return fmt.Errorf("P4_MUTATION_STATE: fact causation or ordinal does not match transaction")
	}
	if len(state.facts) >= state.limits.facts {
		return &mutationLimitError{limit: golem.LimitFacts, max: state.limits.facts}
	}
	if row.EncodedBytes() > state.limits.outboxBytes-state.bytes {
		return &mutationLimitError{limit: golem.LimitOutboxBytes, max: state.limits.outboxBytes}
	}
	state.ordinal = wantOrdinal
	state.bytes += row.EncodedBytes()
	state.facts = append(state.facts, cloneOutboxRow(row))
	state.factEpoch++
	state.factOwners = append(state.factOwners, state.currentScope(ctx))
	state.dirty = true
	return nil
}

func (state *mutationState) beforeParentFactCheckpoint() (int, uint32, error) {
	if state == nil {
		return 0, 0, fmt.Errorf("P4_MUTATION_STATE: transaction state is unavailable")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return 0, 0, fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	return len(state.facts), state.ordinal, nil
}

// completeBeforeParentFacts moves the just-built parent fact ahead of the
// physically earlier dependency segment and canonically re-encodes every
// affected envelope with contiguous declared-graph ordinals.
func (state *mutationState) completeBeforeParentFacts(start int, ordinal uint32, parentFact bool, registry *schema.Registry) error {
	if state == nil || registry == nil || start < 0 {
		return fmt.Errorf("P4_MUTATION_STATE: dependency fact checkpoint is invalid")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished || start > len(state.facts) {
		return fmt.Errorf("P4_MUTATION_STATE: dependency fact checkpoint is stale")
	}
	segment := append([]mutationfact.OutboxRow(nil), state.facts[start:]...)
	owners := append([]*mutationScope(nil), state.factOwners[start:]...)
	if parentFact {
		if len(segment) == 0 {
			return fmt.Errorf("P4_MUTATION_STATE: dependency parent fact is absent")
		}
		segment = append([]mutationfact.OutboxRow{segment[len(segment)-1]}, segment[:len(segment)-1]...)
		owners = append([]*mutationScope{owners[len(owners)-1]}, owners[:len(owners)-1]...)
	}
	for index := range segment {
		envelope, err := decodeRuntimeMutationFact(registry, segment[index])
		if err != nil {
			return err
		}
		envelope, err = envelope.WithTransactionOrdinal(ordinal + uint32(index) + 1)
		if err != nil {
			return err
		}
		metadata, err := mutationfact.Encode(envelope)
		if err != nil {
			return err
		}
		segment[index].TransactionOrdinal = int64(ordinal) + int64(index) + 1
		segment[index].Metadata = metadata
	}
	copy(state.facts[start:], segment)
	state.factEpoch++
	copy(state.factOwners[start:], owners)
	state.registry = registry
	state.ordinal = ordinal + uint32(len(segment))
	return nil
}

func (state *mutationState) addAfterCommit(ctx context.Context, operation golem.HookOperation, model golem.ModelID, invoke func(context.Context) error) error {
	if state == nil || operation == "" || model == (golem.ModelID{}) || invoke == nil {
		return fmt.Errorf("P4_MUTATION_STATE: after-commit work is incomplete")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushed || state.finished {
		return fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	state.after = append(state.after, mutationAfterCommit{operation: operation, model: model, invoke: invoke, owner: state.currentScope(ctx)})
	return nil
}

func (state *mutationState) setInvalidation(invalidate func()) error {
	if state == nil || invalidate == nil {
		return fmt.Errorf("P4_MUTATION_STATE: invalidation callback is required")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.invalidate != nil {
		return fmt.Errorf("P4_MUTATION_STATE: invalidation callback is already configured")
	}
	state.invalidate = invalidate
	return nil
}

func (state *mutationState) poison(ctx context.Context, cause error) {
	if state == nil || cause == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.finished {
		return
	}
	state.failures = append(state.failures, mutationFailure{owner: state.currentScope(ctx), cause: cause})
	if state.failure == nil {
		state.failure = cause
	}
}

func (state *mutationState) flush(ctx context.Context, executor sqlx.ExecerContext, config executionMutationConfig) error {
	if state == nil || executor == nil {
		return fmt.Errorf("P4_MUTATION_STATE: outbox flush requires transaction state and executor")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.finished {
		return fmt.Errorf("P4_MUTATION_STATE: transaction state is already finalized")
	}
	if state.failure != nil {
		return fmt.Errorf("P4_MUTATION_STATE: transaction contains a failed mutation: %w", state.failure)
	}
	if state.flushed {
		return fmt.Errorf("P4_MUTATION_STATE: outbox was already flushed")
	}
	if state.historySeal != nil && (state.historySeal.historyEpoch != state.historyEpoch || state.historySeal.factEpoch != state.factEpoch) {
		return fmt.Errorf("P5_POLICY_HISTORY: mutation evidence changed after historical graph sealing")
	}
	if err := state.sealDependencyCommit(ctx, executor, config); err != nil {
		return err
	}
	statements, err := mutationfact.RenderInsertsAt(config.provider, config.outboxNamespace, state.facts, state.limits.statementParameters)
	if err != nil {
		return err
	}
	for _, statement := range statements {
		observeexec.RecordStatement(ctx)
		if _, err := executor.ExecContext(ctx, statement.SQL(), statement.Args()...); err != nil {
			return fmt.Errorf("P4_MUTATION_OUTBOX: insert facts: %w", err)
		}
	}
	if len(state.facts) != 0 {
		delivery, err := mutationfact.RenderDeliveryInsertAt(config.provider, config.outboxNamespace, state.facts)
		if err != nil {
			return err
		}
		observeexec.RecordStatement(ctx)
		if _, err := executor.ExecContext(ctx, delivery.SQL(), delivery.Args()...); err != nil {
			return fmt.Errorf("P7_MUTATION_DELIVERY: insert causal state: %w", err)
		}
	}
	// Semantic marks are written beside the outbox rows and on the same
	// executor, so a record's shadow-state row and the drain job that will
	// consume it commit or roll back with the write that produced them.
	if len(state.marks) != 0 {
		if config.flushSemantic == nil {
			return fmt.Errorf("P9_SEMANTIC_MARK: execution has semantic marks and no semantic flush owner")
		}
		if err := config.flushSemantic(ctx, executor, append([]semanticMark(nil), state.marks...)); err != nil {
			return err
		}
	}
	state.flushed = true
	return nil
}

func (state *mutationState) hasSemanticMarks() bool {
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return len(state.marks) != 0
}

func (state *mutationState) hasFacts() bool {
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return len(state.facts) != 0
}

func (state *mutationState) committed(ctx context.Context, report func(context.Context, golem.AfterCommitFailure)) {
	if state == nil {
		return
	}
	state.mu.Lock()
	if state.finished {
		state.mu.Unlock()
		return
	}
	state.finished = true
	invalidate := state.invalidate
	dirty := state.dirty
	after := append([]mutationAfterCommit(nil), state.after...)
	state.facts = nil
	state.history, state.historyBytes = nil, 0
	state.historySeal = nil
	state.marks, state.markIndex = nil, nil
	state.after = nil
	state.mu.Unlock()

	if dirty {
		commitreport.From(ctx).Committed()
	}
	if dirty && invalidate != nil {
		invalidate()
	}
	for _, work := range after {
		if err := invokeAfterCommitSafely(ctx, work.invoke); err != nil && report != nil {
			reportAfterCommitSafely(ctx, report, golem.RuntimeAfterCommitFailure(work.operation, work.model, err))
		}
	}
}

func invokeAfterCommitSafely(ctx context.Context, invoke func(context.Context) error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("P4_RUNTIME_AFTER_COMMIT: hook panicked: %v", recovered)
		}
	}()
	return invoke(ctx)
}

func reportAfterCommitSafely(ctx context.Context, report func(context.Context, golem.AfterCommitFailure), failure golem.AfterCommitFailure) {
	defer func() { _ = recover() }()
	report(ctx, failure)
}

func (state *mutationState) discarded() {
	if state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.finished = true
	state.facts = nil
	state.history, state.historyBytes = nil, 0
	state.historySeal = nil
	state.marks, state.markIndex = nil, nil
	state.after = nil
	state.invalidate = nil
}

func newMutationEventID() (mutationfact.EventID, error) {
	var event mutationfact.EventID
	if _, err := cryptorand.Read(event[:]); err != nil {
		return mutationfact.EventID{}, fmt.Errorf("P4_MUTATION_STATE: create event identity: %w", err)
	}
	event[6] = event[6]&0x0f | 0x40
	event[8] = event[8]&0x3f | 0x80
	return event, nil
}

func formatMutationUUID(value mutationfact.CausationID) string {
	const hexadecimal = "0123456789abcdef"
	encoded := make([]byte, 36)
	source, destination := 0, 0
	for source < len(value) {
		if destination == 8 || destination == 13 || destination == 18 || destination == 23 {
			encoded[destination] = '-'
			destination++
		}
		encoded[destination] = hexadecimal[value[source]>>4]
		encoded[destination+1] = hexadecimal[value[source]&15]
		source++
		destination += 2
	}
	return string(encoded)
}

func cloneOutboxRow(row mutationfact.OutboxRow) mutationfact.OutboxRow {
	row.BeforeIdentity = append([]byte(nil), row.BeforeIdentity...)
	row.AfterIdentity = append([]byte(nil), row.AfterIdentity...)
	row.Metadata = append([]byte(nil), row.Metadata...)
	row.DeleteSnapshot = append([]byte(nil), row.DeleteSnapshot...)
	return row
}
