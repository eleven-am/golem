package runtime

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	"github.com/jmoiron/sqlx"
)

type scalarMutationFailureKind uint8

const (
	scalarMutationInvalid scalarMutationFailureKind = iota + 1
	scalarMutationNotFound
	scalarMutationForbidden
	scalarMutationConflict
	scalarMutationProvider
	scalarMutationInvariant
)

type scalarMutationFailure struct {
	kind      scalarMutationFailureKind
	operation mutationir.Operation
	role      mutationsql.Role
	statement uint32
	detail    string
	cause     error
}

func (failure *scalarMutationFailure) Error() string {
	if failure == nil {
		return ""
	}
	return fmt.Sprintf("P4_RUNTIME_MUTATION: operation=%d role=%d statement=%d: %s", failure.operation, failure.role, failure.statement, failure.detail)
}

func (failure *scalarMutationFailure) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.cause
}

// scalarMutationProviderFailureKind translates only the faults the shared
// provider classifier recognises. Driver text, physical constraint names, SQL,
// and values remain exclusively in the trusted cause. Unknown provider failures
// fail closed as BAD_USER_INPUT at the public boundary rather than exposing or
// guessing their semantics.
func scalarMutationProviderFailureKind(err error, faults providerfault.Classifier) scalarMutationFailureKind {
	switch mutationupsert.ClassifyProviderFault(err, faults) {
	case providerfault.Interference, providerfault.UniqueCollision:
		return scalarMutationConflict
	default:
		return scalarMutationProvider
	}
}

func rollbackScalarMutation(transaction *sqlx.Tx, cause error) error {
	if rollbackErr := transaction.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
		return errors.Join(cause, scalarMutationError(0, scalarMutationProvider, 0, 0, "transaction rollback failed", rollbackErr))
	}
	return cause
}

func scalarMutationError(operation mutationir.Operation, kind scalarMutationFailureKind, role mutationsql.Role, statement uint32, detail string, cause error) error {
	return &scalarMutationFailure{kind: kind, operation: operation, role: role, statement: statement, detail: detail, cause: cause}
}

func publicScalarMutationError(model golem.ModelID, err error) error {
	if stale := staleGenerationRefusal(err); stale != nil {
		return stale
	}
	var hook *mutationHookFailure
	if errors.As(err, &hook) {
		return golem.RuntimeOperationError(golem.CodeBadUserInput, string(hook.operation), model, golem.FieldID{}, "mutation hook rejected the operation", err)
	}
	var failure *scalarMutationFailure
	scalar := errors.As(err, &failure)
	if _, limited := limitFailure(err); limited {
		operation := "delete"
		if scalar {
			operation = scalarMutationOperationName(failure.operation)
		}
		public, _ := publicLimitError(operation, model, err)
		return public
	}
	if !scalar {
		return err
	}
	operation := scalarMutationOperationName(failure.operation)
	switch failure.kind {
	case scalarMutationNotFound:
		return golem.RuntimeOperationError(golem.CodeNotFound, operation, model, golem.FieldID{}, "record not found", err)
	case scalarMutationForbidden:
		return golem.RuntimeOperationError(golem.CodeForbidden, operation, model, golem.FieldID{}, "mutation is not authorized", err)
	case scalarMutationConflict:
		return golem.RuntimeOperationError(golem.CodeConflict, operation, model, golem.FieldID{}, "mutation conflicted", err)
	default:
		return golem.RuntimeOperationError(golem.CodeBadUserInput, operation, model, golem.FieldID{}, "mutation could not be completed", err)
	}
}

func scalarMutationOperationName(operation mutationir.Operation) string {
	switch operation {
	case mutationir.Create:
		return "create"
	case mutationir.Update:
		return "update"
	case mutationir.Delete:
		return "delete"
	case mutationir.Upsert:
		return "upsert"
	default:
		return "mutation"
	}
}
