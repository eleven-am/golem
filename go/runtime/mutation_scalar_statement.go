package runtime

import (
	"context"
	"errors"
	"fmt"

	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	"github.com/eleven-am/golem/go/internal/mutation/rowlock"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	readdecode "github.com/eleven-am/golem/go/internal/read/decode"
	"github.com/jmoiron/sqlx"
)

func scalarMutationArguments(operation mutationir.Operation, statementIndex uint32, statement mutationsql.Statement, results []scalarMutationStatementResult) ([]any, error) {
	bindings := statement.Bindings()
	arguments := make([]any, len(bindings))
	for index, binding := range bindings {
		if value, ok := binding.StaticValue(); ok {
			arguments[index] = cloneMutationPhysicalValue(value)
			continue
		}
		source, field, ok := binding.PriorResult()
		if !ok || uint64(source) >= uint64(len(results)) || source >= statementIndex {
			return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "prior-result binding has an invalid source", nil)
		}
		value, present := results[source].fields[field]
		if !present {
			return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "prior-result binding field is absent", nil)
		}
		arguments[index] = cloneMutationPhysicalValue(value)
	}
	return arguments, nil
}

func lockScalarWriteReferences(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, program mutationsql.Program, statementIndex uint32, statement mutationsql.Statement, result scalarMutationExecution) error {
	if statement.Role() != mutationsql.ApplyCreate && statement.Role() != mutationsql.ApplyUpdate {
		return nil
	}
	var before []mutationdecode.Row
	if preimage, ok := result.statement(0); ok && preimage.role == mutationsql.SelectPreImage {
		row, err := mutationdecode.FromReadCells(registry, model, preimage.cells)
		if err != nil {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, statement.Role(), statementIndex, "pre-image could not form a row for reference locking", err)
		}
		before = []mutationdecode.Row{row}
	}
	references, err := rowlock.References(registry, model, program.Writes(), before)
	if err != nil {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, statement.Role(), statementIndex, "referenced rows could not be determined", err)
	}
	if err := binding.lockSession(queryer, registry, provider, binding.mutation.limits.statementParameters).LockReferences(ctx, references); err != nil {
		return scalarMutationError(program.Operation(), scalarMutationProviderFailureKind(err, binding.mutation.faults), statement.Role(), statementIndex, "referenced rows could not be locked", err)
	}
	return nil
}

func lockBatchWriteReferences(ctx context.Context, session rowlock.Session, registry *schema.Registry, model policyir.ModelID, writes []mutationir.ScalarOperation, rows []mutationdecode.Row) error {
	if len(rows) == 0 {
		return nil
	}
	references, err := rowlock.References(registry, model, writes, rows)
	if err != nil {
		return err
	}
	return session.LockReferences(ctx, references)
}

func queryMutationStatement(ctx context.Context, queryer sqlx.QueryerContext, binding *executionBinding, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, operation mutationir.Operation, statementIndex uint32, statement mutationsql.Statement, arguments []any) (scalarMutationStatementResult, error) {
	if statement.Role() != mutationsql.SelectPreImage {
		return queryExactlyOneMutationRow(ctx, queryer, registry, model, provider, operation, statementIndex, statement, arguments, binding.mutation.faults)
	}
	reader, readable := statement.LockReader(arguments)
	if !readable {
		return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "pre-image has no locking read", nil)
	}
	scan, err := exactMutationRowScanner(registry, model, provider, operation, statementIndex, statement)
	if err != nil {
		return scalarMutationStatementResult{}, err
	}
	session := binding.lockSession(queryer, registry, provider, binding.mutation.limits.statementParameters)
	locked, err := rowlock.SelectMatching(ctx, session, []rowlock.Reader{reader}, func(ctx context.Context, _ int) ([]scalarMutationStatementResult, []rowlock.Key, error) {
		row, err := queryExactlyOneMutationRow(ctx, queryer, registry, model, provider, operation, statementIndex, statement, arguments, binding.mutation.faults)
		var failure *scalarMutationFailure
		if errors.As(err, &failure) && failure.kind == scalarMutationNotFound && failure.statement == statementIndex {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		image, err := mutationdecode.FromReadCells(registry, model, row.cells)
		if err != nil {
			return nil, nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "pre-image could not be decoded for locking", err)
		}
		key, err := rowlock.RowKey(registry, image)
		if err != nil {
			return nil, nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "pre-image identity could not be locked", err)
		}
		return []scalarMutationStatementResult{row}, []rowlock.Key{key}, nil
	}, func(_ int, rows *sqlx.Rows, trailing ...any) (scalarMutationStatementResult, error) {
		return scan(rows, trailing...)
	})
	if err != nil {
		var failure *scalarMutationFailure
		if errors.As(err, &failure) {
			return scalarMutationStatementResult{}, err
		}
		return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProviderFailureKind(err, binding.mutation.faults), statement.Role(), statementIndex, "mutation target could not be locked", err)
	}
	if len(locked[0]) != 1 {
		return scalarMutationStatementResult{}, zeroRowMutationError(operation, statement.Role(), statementIndex)
	}
	return locked[0][0], nil
}

func exactMutationRowScanner(registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, operation mutationir.Operation, statementIndex uint32, statement mutationsql.Statement) (func(*sqlx.Rows, ...any) (scalarMutationStatementResult, error), error) {
	if statement.Cardinality() != mutationsql.ExactlyOneRow {
		return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "statement has an unsupported cardinality contract", nil)
	}
	columns := statement.Columns()
	authorizations := statement.AuthorizationColumns()
	if len(columns) == 0 {
		return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "row-producing statement has no result columns", nil)
	}
	seen := make(map[policyir.FieldID]struct{}, len(columns))
	for _, column := range columns {
		if column.FieldID() == (policyir.FieldID{}) {
			return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "result column has a zero field identity", nil)
		}
		if _, duplicate := seen[column.FieldID()]; duplicate {
			return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "result column field appears more than once", nil)
		}
		seen[column.FieldID()] = struct{}{}
	}
	seenAuthorizations := make(map[policyir.FieldID]struct{}, len(authorizations))
	for _, authorization := range authorizations {
		if authorization.FieldID() == (policyir.FieldID{}) {
			return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "authorization column has a zero field identity", nil)
		}
		if _, duplicate := seenAuthorizations[authorization.FieldID()]; duplicate {
			return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "authorization column field appears more than once", nil)
		}
		seenAuthorizations[authorization.FieldID()] = struct{}{}
	}
	fieldOrder := make([]policyir.FieldID, len(columns))
	for index, column := range columns {
		fieldOrder[index] = column.FieldID()
	}
	decoder, err := readdecode.NewFields(model, registry, provider, fieldOrder)
	if err != nil {
		return nil, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "exact mutation decoder could not be built", err)
	}
	return func(rows *sqlx.Rows, trailing ...any) (scalarMutationStatementResult, error) {
		scan := decoder.NewScan()
		destinations := scan.Destinations()
		rawGrants := make([]any, len(authorizations))
		for index := range rawGrants {
			destinations = append(destinations, &rawGrants[index])
		}
		if err := rows.Scan(append(destinations, trailing...)...); err != nil {
			return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProvider, statement.Role(), statementIndex, "mutation row scan failed", err)
		}
		values := scan.RawValues()
		cells, err := scan.Decode()
		if err != nil {
			return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProvider, statement.Role(), statementIndex, "mutation row could not be decoded exactly", err)
		}
		result := scalarMutationStatementResult{role: statement.Role(), fields: make(map[policyir.FieldID]any, len(columns)), cells: cells, grants: make(map[policyir.FieldID]bool, len(authorizations))}
		for index, column := range columns {
			result.fields[column.FieldID()] = cloneMutationPhysicalValue(values[index])
		}
		for index, authorization := range authorizations {
			granted, decodeErr := decodeMutationAuthorizationGrant(rawGrants[index])
			if decodeErr != nil {
				return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProvider, statement.Role(), statementIndex, "field authorization result is not an exact boolean", decodeErr)
			}
			result.grants[authorization.FieldID()] = granted
		}
		return result, nil
	}, nil
}

func queryExactlyOneMutationRow(ctx context.Context, queryer sqlx.QueryerContext, registry *schema.Registry, model policyir.ModelID, provider policyir.Provider, operation mutationir.Operation, statementIndex uint32, statement mutationsql.Statement, arguments []any, faults providerfault.Classifier) (scalarMutationStatementResult, error) {
	scan, err := exactMutationRowScanner(registry, model, provider, operation, statementIndex, statement)
	if err != nil {
		return scalarMutationStatementResult{}, err
	}
	recordQueryerStatement(ctx, queryer)
	rows, err := queryer.QueryxContext(ctx, statement.SQL(), arguments...)
	if err != nil {
		return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProviderFailureKind(err, faults), statement.Role(), statementIndex, "mutation statement failed", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if streamErr := rows.Err(); streamErr != nil {
			return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProviderFailureKind(streamErr, faults), statement.Role(), statementIndex, "mutation result stream failed", streamErr)
		}
		return scalarMutationStatementResult{}, zeroRowMutationError(operation, statement.Role(), statementIndex)
	}
	result, err := scan(rows)
	if err != nil {
		return scalarMutationStatementResult{}, err
	}
	if rows.Next() {
		return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationInvariant, statement.Role(), statementIndex, "mutation statement returned more than one row", nil)
	}
	if err := rows.Err(); err != nil {
		return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProviderFailureKind(err, faults), statement.Role(), statementIndex, "mutation result stream failed", err)
	}
	if err := rows.Close(); err != nil {
		return scalarMutationStatementResult{}, scalarMutationError(operation, scalarMutationProvider, statement.Role(), statementIndex, "mutation result stream could not close", err)
	}
	return result, nil
}

func decodeMutationAuthorizationGrant(value any) (bool, error) {
	switch typed := value.(type) {
	case bool:
		return typed, nil
	case int64:
		if typed == 0 || typed == 1 {
			return typed == 1, nil
		}
	case int32:
		if typed == 0 || typed == 1 {
			return typed == 1, nil
		}
	case []byte:
		if string(typed) == "0" || string(typed) == "1" {
			return string(typed) == "1", nil
		}
	case string:
		if typed == "0" || typed == "1" {
			return typed == "1", nil
		}
	}
	return false, fmt.Errorf("unexpected authorization boolean %T", value)
}

func zeroRowMutationError(operation mutationir.Operation, role mutationsql.Role, statement uint32) error {
	switch role {
	case mutationsql.SelectPreImage:
		return scalarMutationError(operation, scalarMutationNotFound, role, statement, "mutation target was not found", nil)
	case mutationsql.VerifyPostcondition:
		return scalarMutationError(operation, scalarMutationForbidden, role, statement, "persisted mutation result was not authorized", nil)
	case mutationsql.VerifyReference:
		return scalarMutationError(operation, scalarMutationProvider, role, statement, "persisted foreign key names no readable row", nil)
	case mutationsql.ApplyUpdate:
		return scalarMutationError(operation, scalarMutationConflict, role, statement, "locked update target changed before application", nil)
	case mutationsql.ApplyDelete:
		return scalarMutationError(operation, scalarMutationConflict, role, statement, "locked delete target changed before application", nil)
	default:
		return scalarMutationError(operation, scalarMutationInvariant, role, statement, "row-producing mutation statement returned no row", nil)
	}
}
