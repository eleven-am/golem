package graphql

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	"github.com/eleven-am/golem/go/internal/mcpinput"
	"github.com/eleven-am/golem/go/internal/pagecontract"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
)

func publicError(code, message string) Error {
	return Error{Message: message, Extensions: map[string]any{"code": code}}
}

// PresentError maps Golem's transport-neutral public failures without exposing
// wrapped policy, SQL, driver, file, or stack details. Unknown failures are
// reported through the trusted callback and presented as INTERNAL_SERVER_ERROR.
func PresentError(ctx context.Context, err error, path []any, report func(context.Context, error)) Error {
	if response, rooted := compileerr.RootOf(err); rooted && path == nil {
		path = []any{response}
	}
	var compileFailure *compileerr.Error
	if errors.Is(err, pagecontract.ErrInvalidKeyset) || errors.As(err, &compileFailure) && errors.Is(compileFailure.Cause(), pagecontract.ErrInvalidKeyset) {
		return Error{Message: "The list continuation is invalid. Restart from the first page.", Path: append([]any(nil), path...), Extensions: map[string]any{"code": "CURSOR_INVALID"}}
	}
	if errors.Is(err, semanticruntime.ErrStaleGeneration) {
		return Error{Message: semanticruntime.StaleGenerationMessage, Path: append([]any(nil), path...), Extensions: map[string]any{"code": semanticruntime.StaleGenerationCode}}
	}
	// Re-entry is an application integration error even when a mutation
	// boundary wraps the cause in a generic client-input error.
	if errors.Is(err, providerhandle.ErrMutationWriterReentry) {
		return presentInternalError(ctx, err, path, report)
	}
	if errors.As(err, &compileFailure) && !compileFailure.Internal() {
		return presentCompileError(compileFailure, path)
	}
	var failure *golem.Error
	if errors.As(err, &failure) {
		if report != nil && failure.Code == golem.CodeLimitExceeded && failure.Limit == golem.LimitListItems {
			report(ctx, err)
		}
		mcpinput.Record(ctx, mcpinput.Detail{
			Code: string(failure.Code), Field: failure.InputField, Reason: string(failure.Reason),
			Message: failure.Message, Path: path,
		})
		return Error{Message: failure.Message, Path: append([]any(nil), path...), Extensions: publicErrorExtensions(failure)}
	}
	if code, ok := events.CodeOf(err); ok {
		presented := Error{Message: string(code), Path: append([]any(nil), path...), Extensions: map[string]any{"code": string(code)}}
		if reason, reasoned := events.ReasonOf(err); reasoned {
			presented.Extensions["reason"] = string(reason)
			var failure *events.Error
			if code != events.CodeSubscriptionResync && errors.As(err, &failure) && failure.Detail() != "" {
				presented.Message = string(code) + ": " + failure.Detail()
			}
		}
		if code == events.CodeSubscriptionResync {
			if _, present := presented.Extensions["reason"]; !present {
				presented.Extensions["reason"] = string(events.ReasonResyncRequired)
			}
			if events.RetainsSnapshot(err) {
				presented.Extensions["retainSnapshot"] = true
			}
		}
		return presented
	}
	return presentInternalError(ctx, err, path, report)
}

func presentInternalError(ctx context.Context, err error, path []any, report func(context.Context, error)) Error {
	if report != nil && err != nil {
		report(ctx, err)
	}
	result := publicError("INTERNAL_SERVER_ERROR", "internal server error")
	result.Path = append([]any(nil), path...)
	return result
}
func presentCompileError(failure *compileerr.Error, path []any) Error {
	extensions := map[string]any{"code": "BAD_USER_INPUT"}
	if reason := failure.Reason(); reason != "" {
		extensions["reason"] = string(reason)
	}
	if argument := failure.Argument(); argument != "" {
		extensions["argument"] = argument
	}
	if limit := failure.Limit(); limit != "" {
		extensions["limit"] = limit
	}
	if maximum, ok := failure.Max(); ok {
		extensions["max"] = maximum
	}
	if minimum, ok := failure.Min(); ok {
		extensions["min"] = minimum
	}
	if expected := failure.ExpectedType(); expected != "" {
		extensions["expectedType"] = expected
	}
	if allowed := failure.AllowedValues(); len(allowed) != 0 {
		extensions["allowedValues"] = allowed
	}
	if example := failure.Example(); example != "" {
		extensions["example"] = example
	}
	return Error{Message: failure.Message(), Path: append([]any(nil), path...), Extensions: extensions}
}

func publicErrorExtensions(failure *golem.Error) map[string]any {
	extensions := map[string]any{"code": string(failure.Code)}
	if failure.Reason != "" {
		extensions["reason"] = string(failure.Reason)
	}
	if failure.InputField != "" {
		extensions["field"] = failure.InputField
	}
	if failure.Limit != "" {
		extensions["limit"] = string(failure.Limit)
		extensions["max"] = failure.LimitMax
	}
	if failure.Code == golem.CodeCommittedResultUnavailable {
		extensions["committed"] = true
	}
	if failure.Unreadable != 0 {
		extensions["unreadable"] = failure.Unreadable
	}
	return extensions
}
