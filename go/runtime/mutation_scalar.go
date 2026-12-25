package runtime

import (
	"context"

	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readdecode "github.com/eleven-am/golem/go/internal/read/decode"
)

// scalarMutationExecution is the exact physical handoff between the closed
// mutation SQL program and P4's logical decoder/result builder. It is private
// deliberately: driver values must never become an application-facing result
// or an authorization input.
type scalarMutationExecution struct {
	operation  mutationir.Operation
	statements []scalarMutationStatementResult
}

type scalarMutationStatementResult struct {
	role   mutationsql.Role
	fields map[policyir.FieldID]any
	cells  []readdecode.Cell
	grants map[policyir.FieldID]bool
}

type scalarMutationStatementObserver func(context.Context, *executionBinding, uint32, scalarMutationExecution) error

type scalarMutationVerifiedObserver func(context.Context, *executionBinding, mutationsql.Program, scalarMutationExecution) error

func (execution scalarMutationExecution) statement(index uint32) (scalarMutationStatementResult, bool) {
	if uint64(index) >= uint64(len(execution.statements)) {
		return scalarMutationStatementResult{}, false
	}
	return execution.statements[index].clone(), true
}

func (result scalarMutationStatementResult) clone() scalarMutationStatementResult {
	copy := scalarMutationStatementResult{role: result.role, fields: make(map[policyir.FieldID]any, len(result.fields)), cells: append([]readdecode.Cell(nil), result.cells...), grants: make(map[policyir.FieldID]bool, len(result.grants))}
	for field, value := range result.fields {
		copy.fields[field] = cloneMutationPhysicalValue(value)
	}
	for field, granted := range result.grants {
		copy.grants[field] = granted
	}
	return copy
}

func (execution *scalarMutationExecution) record(program mutationsql.Program, row scalarMutationStatementResult) error {
	execution.statements = append(execution.statements, row)
	if row.role != mutationsql.StampVersion || program.Operation() != mutationir.Create {
		return nil
	}
	index := program.IdentityVerification().AfterStatement()
	if uint64(index) >= uint64(len(execution.statements)) {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, row.role, index, "version stamp has no create image", nil)
	}
	execution.statements[index] = execution.statements[index].withStamp(row)
	return nil
}

func (result scalarMutationStatementResult) withStamp(stamp scalarMutationStatementResult) scalarMutationStatementResult {
	merged := result.clone()
	for _, cell := range stamp.cells {
		replaced := false
		for index, existing := range merged.cells {
			if existing.FieldID() == cell.FieldID() {
				merged.cells[index], replaced = cell, true
			}
		}
		if !replaced {
			merged.cells = append(merged.cells, cell)
		}
	}
	for field, value := range stamp.fields {
		merged.fields[field] = cloneMutationPhysicalValue(value)
	}
	return merged
}
