package runtime

import (
	"context"
	"fmt"
	"time"

	"github.com/eleven-am/golem/go/golem"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/jmoiron/sqlx"
)

// executeVersionedScalarProgramAfterPrecheck consumes the one already locked,
// expectation-validated pre-image as statement zero and executes only the CAS
// remainder. Re-selecting after the before hook would both add work and mask an
// incomplete original authorization snapshot.
func executeVersionedScalarProgramAfterPrecheck(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, program mutationsql.Program, preimage scalarMutationStatementResult, observer scalarMutationStatementObserver, verified scalarMutationVerifiedObserver) (execution scalarMutationExecution, executionErr error) {
	defer func() {
		if executionErr == nil || binding == nil || !binding.mutation.enabled {
			return
		}
		if state, err := binding.mutationState(); err == nil {
			state.poison(ctx, executionErr)
		}
	}()
	if queryer == nil || !program.RequiresConcurrencyPrecheck() || preimage.role != mutationsql.SelectPreImage {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "validated concurrency pre-image is required", nil)
	}
	statements := program.Statements()
	if len(statements) < 2 || statements[0].Role() != mutationsql.SelectPreImage {
		return scalarMutationExecution{}, scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "concurrency program has no apply remainder", nil)
	}
	result := scalarMutationExecution{operation: program.Operation(), statements: make([]scalarMutationStatementResult, 1, len(statements))}
	result.statements[0] = preimage.clone()
	var cascade *cascadeEffects
	if observer != nil {
		if err := observer(ctx, binding, 0, result); err != nil {
			return scalarMutationExecution{}, err
		}
	}
	for index := 1; index < len(statements); index++ {
		if contextErr := ctx.Err(); contextErr != nil {
			return scalarMutationExecution{}, contextErr
		}
		statement := statements[index]
		arguments, err := scalarMutationArguments(program.Operation(), uint32(index), statement, result.statements)
		if err != nil {
			return scalarMutationExecution{}, err
		}
		if statement.Role() == mutationsql.ApplyDelete {
			if cascade, err = captureScalarCascade(ctx, queryer, binding, registry, model, provider, result); err != nil {
				return scalarMutationExecution{}, err
			}
		}
		if err := lockScalarWriteReferences(ctx, queryer, binding, registry, model, provider, program, uint32(index), statement, result); err != nil {
			return scalarMutationExecution{}, err
		}
		row, err := queryMutationStatement(ctx, queryer, binding, registry, model, provider, program.Operation(), uint32(index), statement, arguments)
		if err != nil {
			return scalarMutationExecution{}, err
		}
		if err := result.record(program, row); err != nil {
			return scalarMutationExecution{}, err
		}
		if err := recordScalarHistory(ctx, binding, registry, model, program, result, row); err != nil {
			return scalarMutationExecution{}, err
		}
		if row.role == mutationsql.ApplyDelete {
			if err := recordAppliedScalarCascadeHistory(ctx, queryer, binding, registry, provider, cascade); err != nil {
				return scalarMutationExecution{}, err
			}
		}
		if observer != nil {
			if err := observer(ctx, binding, uint32(index), result); err != nil {
				return scalarMutationExecution{}, err
			}
		}
	}
	if err := commitScalarMutationExecution(ctx, binding, registry, model, program, result, verified); err != nil {
		return scalarMutationExecution{}, err
	}
	if err := commitScalarCascade(ctx, queryer, binding, registry, provider, cascade); err != nil {
		return scalarMutationExecution{}, err
	}
	return result, nil
}

// commitScalarMutationExecution is the single owner of everything a scalar
// program must do after its statements have run. Both the ordinary kernel and
// the optimistic-concurrency kernel reach it, so no scalar write can skip
// identity verification, field authorization, row accounting, or fact capture.
func commitScalarMutationExecution(ctx context.Context, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, program mutationsql.Program, result scalarMutationExecution, verified scalarMutationVerifiedObserver) error {
	if err := verifyScalarMutationIdentity(program, result.statements); err != nil {
		return err
	}
	if err := verifyScalarMutationFieldAuthorizations(registry, program, result.statements); err != nil {
		return err
	}
	if verified != nil {
		if err := verified(ctx, binding, program, result); err != nil {
			return err
		}
	}
	if binding == nil || !binding.mutation.enabled {
		return nil
	}
	state, err := binding.mutationState()
	if err != nil {
		return err
	}
	if err := state.touch(ctx, 1); err != nil {
		state.poison(ctx, err)
		return scalarMutationError(program.Operation(), scalarMutationInvalid, 0, 0, "touched rows exceed the configured limit", err)
	}
	if requirement := program.FactRequirement(); requirement.Enabled() {
		before, after, imageErr := scalarMutationFactImages(registry, model, program, result)
		if imageErr != nil {
			state.poison(ctx, imageErr)
			return imageErr
		}
		if _, factErr := state.buildFact(ctx, registry, requirement, before, after, time.Now()); factErr != nil {
			state.poison(ctx, factErr)
			return factErr
		}
	}
	if program.SemanticIndexed() {
		if markErr := markScalarSemanticRecord(ctx, state, registry, model, program, result); markErr != nil {
			state.poison(ctx, markErr)
			return markErr
		}
	}
	return nil
}

func captureScalarCascade(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, result scalarMutationExecution) (*cascadeEffects, error) {
	if binding == nil || !binding.mutation.enabled || len(registry.DeleteEffects(golem.ModelID(model))) == 0 {
		return nil, nil
	}
	preimage, ok := result.statement(0)
	if !ok {
		return nil, scalarMutationError(mutationir.Delete, scalarMutationInvariant, mutationsql.ApplyDelete, 0, "delete has no locked pre-image", nil)
	}
	parent, err := mutationdecode.FromReadCells(registry, model, preimage.cells)
	if err != nil {
		return nil, scalarMutationError(mutationir.Delete, scalarMutationInvariant, mutationsql.ApplyDelete, 0, "locked pre-image could not form a row", err)
	}
	state, err := binding.mutationState()
	if err != nil {
		return nil, err
	}
	effects, err := captureCascadeEffects(ctx, queryer, registry, provider, binding.mutation.limits, state, model, []mutationdecode.Row{parent})
	if err != nil && mutationupsert.Interference(err, binding.mutation.faults) {
		return nil, scalarMutationError(mutationir.Delete, scalarMutationConflict, mutationsql.ApplyDelete, 0, "cascaded rows could not be locked", err)
	}
	return effects, err
}

func commitScalarCascade(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, provider policyir.Provider, cascade *cascadeEffects) error {
	if cascade.empty() {
		return nil
	}
	state, err := binding.mutationState()
	if err != nil {
		return err
	}
	if err := recordCascadeEffects(ctx, queryer, registry, provider, binding.mutation.limits, state, cascade); err != nil {
		state.poison(ctx, err)
		return err
	}
	return nil
}

func scalarMutationFactImages(registry *schema.Registry, model policyir.ModelID, program mutationsql.Program, execution scalarMutationExecution) (*mutationdecode.Row, *mutationdecode.Row, error) {
	requirement := program.FactRequirement()
	action, enabled := requirement.Action()
	if !enabled {
		return nil, nil, nil
	}
	verification := program.IdentityVerification()
	decodeAt := func(index uint32) (*mutationdecode.Row, error) {
		statement, ok := execution.statement(index)
		if !ok {
			return nil, fmt.Errorf("fact image statement %d is absent", index)
		}
		row, err := mutationdecode.FromReadCells(registry, model, statement.cells)
		if err != nil {
			return nil, err
		}
		return &row, nil
	}
	switch action {
	case mutationir.FactCreated:
		after, err := decodeAt(verification.AfterStatement())
		if err != nil {
			return nil, nil, err
		}
		return nil, after, err
	case mutationir.FactUpdated:
		beforeIndex, ok := verification.BeforeStatement()
		if !ok {
			return nil, nil, fmt.Errorf("updated fact has no before-image statement")
		}
		before, err := decodeAt(beforeIndex)
		if err != nil {
			return nil, nil, err
		}
		after, err := decodeAt(verification.AfterStatement())
		return before, after, err
	case mutationir.FactDeleted:
		beforeIndex, ok := verification.BeforeStatement()
		if !ok {
			return nil, nil, fmt.Errorf("deleted fact has no before-image statement")
		}
		before, err := decodeAt(beforeIndex)
		return before, nil, err
	default:
		return nil, nil, fmt.Errorf("unknown fact action %d", action)
	}
}
