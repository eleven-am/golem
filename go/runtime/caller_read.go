package runtime

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
)

// CallerExecuteFrozenRead is the model-erased P3 execution seam used by the
// generated GraphQL adapter. It preserves the ordinary caller lifecycle:
// generated typed before hooks may transform the frozen request, every
// transformation is rebound before later hooks observe it, P3 owns all policy
// and SQL work, and generated typed after hooks receive only masked rows.
func CallerExecuteFrozenRead[P, A any](ctx context.Context, caller *Caller[P, A], request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	return callerExecuteFrozenRead(ctx, caller, request, nil)
}

func callerExecuteFrozenRead[P, A any](ctx context.Context, caller *Caller[P, A], request golem.FrozenReadRequest, admit func(golem.FrozenReadRequest, PreparedRead) error) ([]golem.RuntimeModelRow, error) {
	if caller == nil || caller.app == nil || ctx == nil {
		return nil, golem.RuntimeReadError(golem.CodeUnauthenticated, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "caller execution is unavailable", nil)
	}
	envelope, err := golem.RuntimeReadHookRequestFromFrozen(request)
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read request is invalid", err)
	}
	hookContext := golem.RuntimeContextWithActor(ctx, caller.actor)
	transformed, err := invokeReadBeforeHooks(hookContext, caller.app.bindings, envelope, func(value golem.RuntimeReadHookRequest) error {
		_, prepareErr := caller.Prepare(value.Request())
		return prepareErr
	})
	if err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(request.Operation()), request.ModelID(), golem.FieldID{}, "read hook rejected the operation", err)
	}
	prepared, err := caller.Prepare(transformed.Request())
	if err != nil {
		return nil, err
	}
	if admit != nil {
		if err := admit(transformed.Request(), prepared); err != nil {
			return nil, err
		}
	}
	rows, err := executeRuntimeRows(ctx, caller.app, prepared)
	if err != nil {
		return nil, err
	}
	found := len(rows) != 0
	switch prepared.Operation() {
	case golem.ReadFindUnique:
		if len(rows) == 0 {
			return nil, golem.RuntimeReadError(golem.CodeNotFound, "findUnique", prepared.ModelID(), golem.FieldID{}, "record not found", nil)
		}
		if len(rows) != 1 {
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, "findUnique", prepared.ModelID(), golem.FieldID{}, "unique read returned an invalid cardinality", fmt.Errorf("rows=%d", len(rows)))
		}
	case golem.ReadFindFirst:
		if len(rows) > 1 {
			return nil, golem.RuntimeReadError(golem.CodeBadUserInput, "findFirst", prepared.ModelID(), golem.FieldID{}, "first read returned an invalid cardinality", fmt.Errorf("rows=%d", len(rows)))
		}
	case golem.ReadFindMany:
	default:
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(prepared.Operation()), prepared.ModelID(), golem.FieldID{}, "operation is not row-shaped", nil)
	}
	if err := invokeReadResultHooks(hookContext, caller.app.bindings, golem.RuntimeReadHookRows(transformed, rows, found)); err != nil {
		return nil, golem.RuntimeReadError(golem.CodeBadUserInput, operationName(prepared.Operation()), prepared.ModelID(), golem.FieldID{}, "read hook rejected the result", err)
	}
	return rows, nil
}

// ExecuteFrozenRead is the method form of CallerExecuteFrozenRead.
func (caller *Caller[P, A]) ExecuteFrozenRead(ctx context.Context, request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {
	return CallerExecuteFrozenRead(ctx, caller, request)
}
