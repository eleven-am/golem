package runtime

import (
	"bytes"
	"fmt"
	"reflect"
	"time"

	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	readdecode "github.com/eleven-am/golem/go/internal/read/decode"
)

func verifyScalarMutationFieldAuthorizations(registry *schema.Registry, program mutationsql.Program, results []scalarMutationStatementResult) error {
	if program.Operation() != mutationir.Update || program.Stance() != mutationir.Caller {
		return nil
	}
	verification := program.IdentityVerification()
	beforeIndex, hasBefore := verification.BeforeStatement()
	afterIndex := verification.AfterStatement()
	if !hasBefore || uint64(beforeIndex) >= uint64(len(results)) || uint64(afterIndex) >= uint64(len(results)) {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "field authorization images are absent", nil)
	}
	authored := program.AuthoredFields()
	beforeCells := make(map[policyir.FieldID]readdecode.Cell, len(results[beforeIndex].cells))
	for _, cell := range results[beforeIndex].cells {
		beforeCells[cell.FieldID()] = cell
	}
	afterCells := make(map[policyir.FieldID]readdecode.Cell, len(results[afterIndex].cells))
	for _, cell := range results[afterIndex].cells {
		afterCells[cell.FieldID()] = cell
	}
	beforeImage := make([]mutationdecode.Cell, 0, len(authored))
	afterImage := make([]mutationdecode.Cell, 0, len(authored))
	for _, field := range authored {
		before, beforeOK := beforeCells[field]
		after, afterOK := afterCells[field]
		if !beforeOK || !afterOK {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.ApplyUpdate, afterIndex, "authored field is absent from exact before/after images", nil)
		}
		beforeCell, err := exactMutationCell(before)
		if err != nil {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.SelectPreImage, beforeIndex, "locked authored field could not form an exact image", err)
		}
		afterCell, err := exactMutationCell(after)
		if err != nil {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.ApplyUpdate, afterIndex, "persisted authored field could not form an exact image", err)
		}
		beforeImage = append(beforeImage, beforeCell)
		afterImage = append(afterImage, afterCell)
	}
	beforeRow, err := mutationdecode.NewRow(registry, program.ModelID(), beforeImage)
	if err != nil {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.SelectPreImage, beforeIndex, "locked authored image is invalid", err)
	}
	afterRow, err := mutationdecode.NewRow(registry, program.ModelID(), afterImage)
	if err != nil {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.ApplyUpdate, afterIndex, "persisted authored image is invalid", err)
	}
	changed, err := mutationdecode.AuthoredFields(registry, beforeRow, afterRow, authored)
	if err != nil {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.ApplyUpdate, afterIndex, "exact authored-field diff failed", err)
	}
	for _, field := range changed {
		granted, present := results[beforeIndex].grants[field]
		if !present {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, mutationsql.SelectPreImage, beforeIndex, "changed caller-authored field has no precomputed grant", nil)
		}
		if !granted {
			return scalarMutationError(program.Operation(), scalarMutationForbidden, mutationsql.ApplyUpdate, afterIndex, "changed caller-authored field was denied on the locked pre-image", nil)
		}
	}
	return nil
}

func exactMutationCell(cell readdecode.Cell) (mutationdecode.Cell, error) {
	if cell.IsNull() {
		return mutationdecode.Null(cell.FieldID()), nil
	}
	value, ok := cell.PolicyValue()
	if !ok {
		return mutationdecode.Cell{}, fmt.Errorf("decoded cell has no exact policy value")
	}
	return mutationdecode.Value(cell.FieldID(), value), nil
}

func verifyScalarMutationIdentity(program mutationsql.Program, results []scalarMutationStatementResult) error {
	verification := program.IdentityVerification()
	fields := verification.Fields()
	if len(fields) == 0 {
		return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "identity verification has no fields", nil)
	}
	after, err := scalarMutationIdentityTuple(program.Operation(), results, verification.AfterStatement(), fields)
	if err != nil {
		return err
	}
	beforeIndex, hasBefore := verification.BeforeStatement()
	switch verification.Behavior() {
	case mutationir.IdentityProduced:
		if hasBefore {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "produced identity unexpectedly has a before image", nil)
		}
	case mutationir.IdentityUnchanged:
		if !hasBefore {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "unchanged identity has no before image", nil)
		}
		before, tupleErr := scalarMutationIdentityTuple(program.Operation(), results, beforeIndex, fields)
		if tupleErr != nil {
			return tupleErr
		}
		for index := range before {
			if !equalMutationPhysicalValue(before[index], after[index]) {
				return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "an identity declared unchanged was modified", nil)
			}
		}
	case mutationir.IdentityMayChange:
		if !hasBefore {
			return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "changeable identity has no before image", nil)
		}
		if _, tupleErr := scalarMutationIdentityTuple(program.Operation(), results, beforeIndex, fields); tupleErr != nil {
			return tupleErr
		}
	default:
		return scalarMutationError(program.Operation(), scalarMutationInvariant, 0, 0, "identity behavior is invalid for a scalar mutation", nil)
	}
	return nil
}

func scalarMutationIdentityTuple(operation mutationir.Operation, results []scalarMutationStatementResult, statement uint32, fields []policyir.FieldID) ([]any, error) {
	if uint64(statement) >= uint64(len(results)) {
		return nil, scalarMutationError(operation, scalarMutationInvariant, 0, statement, "identity statement is absent", nil)
	}
	tuple := make([]any, len(fields))
	for index, field := range fields {
		value, present := results[statement].fields[field]
		if !present {
			return nil, scalarMutationError(operation, scalarMutationInvariant, results[statement].role, statement, "identity field is absent", nil)
		}
		tuple[index] = cloneMutationPhysicalValue(value)
	}
	return tuple, nil
}

func equalMutationPhysicalValue(left, right any) bool {
	switch typed := left.(type) {
	case []byte:
		other, ok := right.([]byte)
		return ok && bytes.Equal(typed, other)
	case time.Time:
		other, ok := right.(time.Time)
		return ok && typed.Equal(other)
	default:
		return reflect.DeepEqual(left, right)
	}
}

func cloneMutationPhysicalValue(value any) any {
	switch typed := value.(type) {
	case []byte:
		if typed == nil {
			return typed
		}
		return append([]byte{}, typed...)
	case time.Time:
		return typed
	default:
		return value
	}
}
