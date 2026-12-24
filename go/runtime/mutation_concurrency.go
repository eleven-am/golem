package runtime

import (
	"bytes"
	"context"
	"fmt"
	"math"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/concurrencyclaim"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
)

// scalarConcurrencyClaim retains only the closed comparable claim. The raw
// caller value is never recovered for a SQL bind; after the authorized row is
// locked, the observed database value owns the CAS argument.
type scalarConcurrencyClaim struct {
	existing concurrencyclaim.ExistingVersion
}

type observedConcurrencyClaim interface {
	validateObserved(scalarMutationStatementResult, policyir.FieldID, mutationir.Operation) error
}

type existingExpectationConcurrencyClaim struct {
	expectation concurrencyclaim.ConcurrencyExpectation
}

type absentUpsertFaultStage uint8

const (
	absentUpsertFaultBegin absentUpsertFaultStage = iota + 1
	absentUpsertFaultGuard
	absentUpsertFaultAuthorizedProbe
	absentUpsertFaultExactProbe
	absentUpsertFaultBeforeCreate
	absentUpsertFaultCleanup
	absentUpsertFaultFinish
)

type absentUpsertFault func(absentUpsertFaultStage, *sqlxUpsertAttempt) error
type absentUpsertFaultContextKey struct{}

type concurrencyAbortFailure struct{ cause error }

func (failure *concurrencyAbortFailure) Error() string {
	return "optimistic-concurrency attempt abort failed"
}
func (failure *concurrencyAbortFailure) Unwrap() error { return failure.cause }
func (*concurrencyAbortFailure) UntrustedRetryCause()  {}

type absentCreateRollbackFailure struct{ cause error }

func (failure *absentCreateRollbackFailure) Error() string {
	return "expect-absent create savepoint rollback failed"
}
func (failure *absentCreateRollbackFailure) Unwrap() error { return failure.cause }
func (*absentCreateRollbackFailure) UntrustedRetryCause()  {}

// contextWithAbsentUpsertFault is an unexported deterministic provider-fault
// seam used only by runtime acceptance tests. Production contexts never carry
// this key; the mutation protocol remains otherwise unchanged.
func contextWithAbsentUpsertFault(ctx context.Context, fault absentUpsertFault) context.Context {
	if ctx == nil || fault == nil {
		return ctx
	}
	return context.WithValue(ctx, absentUpsertFaultContextKey{}, fault)
}

func applyAbsentUpsertFault(ctx context.Context, stage absentUpsertFaultStage, attempt *sqlxUpsertAttempt) error {
	if ctx == nil {
		return nil
	}
	fault, _ := ctx.Value(absentUpsertFaultContextKey{}).(absentUpsertFault)
	if fault == nil {
		return nil
	}
	return fault(stage, attempt)
}

func freezeScalarConcurrencyClaim(value golem.ExistingVersion) (scalarConcurrencyClaim, error) {
	claim := concurrencyclaim.ExistingVersion(value)
	if !concurrencyclaim.ValidExistingVersion(claim) {
		return scalarConcurrencyClaim{}, fmt.Errorf("P4_RUNTIME_CONCURRENCY: existing-version expectation is invalid")
	}
	return scalarConcurrencyClaim{existing: claim}, nil
}

func observedConcurrencyVersion(result scalarMutationStatementResult, field policyir.FieldID, operation mutationir.Operation) (int64, error) {
	var observed int64
	found := false
	for _, cell := range result.cells {
		if cell.FieldID() != field || cell.IsNull() {
			continue
		}
		value, ok := cell.PolicyValue()
		if !ok {
			break
		}
		observed, ok = value.Signed()
		found = ok && value.Kind() == policyir.ValueInt64
		break
	}
	if !found || observed < 1 {
		return 0, scalarMutationError(operation, scalarMutationInvariant, mutationsql.SelectPreImage, 0, "locked concurrency token is invalid", nil)
	}
	if observed == math.MaxInt64 {
		return 0, scalarMutationError(operation, scalarMutationConflict, mutationsql.SelectPreImage, 0, "mutation concurrency token is exhausted", nil)
	}
	return observed, nil
}

func (claim scalarConcurrencyClaim) validateObserved(result scalarMutationStatementResult, field policyir.FieldID, operation mutationir.Operation) error {
	observed, err := observedConcurrencyVersion(result, field, operation)
	if err != nil {
		return err
	}
	if claim.existing != concurrencyclaim.NewExistingVersion(observed) {
		return scalarMutationError(operation, scalarMutationConflict, mutationsql.SelectPreImage, 0, "mutation expectation is stale", nil)
	}
	return nil
}

func (claim existingExpectationConcurrencyClaim) validateObserved(result scalarMutationStatementResult, field policyir.FieldID, operation mutationir.Operation) error {
	observed, err := observedConcurrencyVersion(result, field, operation)
	if err != nil {
		return err
	}
	if claim.expectation != concurrencyclaim.NewExistingExpectation(observed) {
		return scalarMutationError(operation, scalarMutationConflict, mutationsql.SelectPreImage, 0, "mutation expectation is stale", nil)
	}
	return nil
}

func requireVersionedModel(registry *schema.Registry, model golem.ModelID, operation string) error {
	if registry == nil {
		return golem.RuntimeOperationError(golem.CodeBadUserInput, operation, model, golem.FieldID{}, "mutation request is invalid", fmt.Errorf("optimistic-concurrency registry is absent"))
	}
	fact, ok := registry.Model(model)
	if !ok {
		return golem.RuntimeOperationError(golem.CodeBadUserInput, operation, model, golem.FieldID{}, "mutation request is invalid", fmt.Errorf("optimistic-concurrency model is absent"))
	}
	if _, enabled := fact.OptimisticConcurrency(); !enabled {
		return golem.RuntimeOperationError(golem.CodeBadUserInput, operation, model, golem.FieldID{}, "mutation request is invalid", fmt.Errorf("model does not declare optimistic concurrency"))
	}
	return nil
}

func refuseLegacyVersionedMutation(registry *schema.Registry, model golem.ModelID, operation string) error {
	if registry == nil {
		return nil
	}
	fact, ok := registry.Model(model)
	if !ok {
		return nil
	}
	if _, enabled := fact.OptimisticConcurrency(); !enabled {
		return nil
	}
	return golem.RuntimeOperationError(golem.CodeBadUserInput, operation, model, golem.FieldID{}, "mutation request is invalid", fmt.Errorf("optimistic-concurrency mutation requires an explicit expectation"))
}

func equalFrozenMutationTarget(left, right golem.FrozenMutationTarget) bool {
	l, r := left.Selector(), right.Selector()
	if l.ModelID() != r.ModelID() || l.KeyID() != r.KeyID() || !equalGolemFieldIDs(l.Fields(), r.Fields()) || !bytes.Equal(left.SelectorPredicate().CanonicalBytes(), right.SelectorPredicate().CanonicalBytes()) {
		return false
	}
	leftGuard, leftHasGuard := left.Guard()
	rightGuard, rightHasGuard := right.Guard()
	return leftHasGuard == rightHasGuard && (!leftHasGuard || bytes.Equal(leftGuard.CanonicalBytes(), rightGuard.CanonicalBytes()))
}

func equalGolemFieldIDs(left, right []golem.FieldID) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
