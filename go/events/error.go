package events

import (
	"errors"
	"fmt"
)

// ErrorCode classifies an events failure. Read it from any error with CodeOf
// and switch on the constants below; the string is stable and is what GraphQL
// reports in extensions.code.
type ErrorCode string

const (
	CodeEventConfig              ErrorCode = "GOLEM_EVENT_CONFIG"
	CodeEventCodec               ErrorCode = "GOLEM_EVENT_CODEC"
	CodeEventSourceClosed        ErrorCode = "GOLEM_EVENT_SOURCE_CLOSED"
	CodeEventTransport           ErrorCode = "GOLEM_EVENT_TRANSPORT"
	CodeEventPublisherRunning    ErrorCode = "GOLEM_EVENT_PUBLISHER_RUNNING"
	CodeEventPoison              ErrorCode = "GOLEM_EVENT_POISON"
	CodeSubscriptionInvalid      ErrorCode = "GOLEM_SUBSCRIPTION_INVALID"
	CodeSubscriptionOverflow     ErrorCode = "GOLEM_SUBSCRIPTION_OVERFLOW"
	CodeSubscriptionRevalidation ErrorCode = "GOLEM_SUBSCRIPTION_REVALIDATION"
	CodeSubscriptionSourceClosed ErrorCode = "GOLEM_SUBSCRIPTION_SOURCE_CLOSED"
	CodeSubscriptionCancelled    ErrorCode = "GOLEM_SUBSCRIPTION_CANCELLED"
	CodeSubscriptionForbidden    ErrorCode = "GOLEM_SUBSCRIPTION_FORBIDDEN"
	CodeSubscriptionLimit        ErrorCode = "GOLEM_SUBSCRIPTION_LIMIT"
	CodeCDCInvalid               ErrorCode = "GOLEM_CDC_INVALID"
	CodeCDCUnavailable           ErrorCode = "GOLEM_CDC_UNAVAILABLE"

	// CodeSubscriptionResync ends a subscription whose event source was lost
	// mid-stream, so events may have been skipped. The client must refetch the
	// state it derives from events and subscribe again.
	CodeSubscriptionResync ErrorCode = "GOLEM_SUBSCRIPTION_RESYNC"
)

// Reason refines an ErrorCode, chiefly CodeSubscriptionResync and
// CodeSubscriptionInvalid, with why a stream ended or was refused. Read it with
// ReasonOf; GraphQL reports it in extensions.reason.
type Reason string

const (
	ReasonAuthorizationChanged   Reason = "AUTHORIZATION_CHANGED"
	ReasonCoverageLost           Reason = "COVERAGE_LOST"
	ReasonDependencyChanged      Reason = "DEPENDENCY_CHANGED"
	ReasonDependencyUnobservable Reason = "DEPENDENCY_UNOBSERVABLE"
	ReasonMembershipUnverifiable Reason = "MEMBERSHIP_UNVERIFIABLE"
	ReasonPolicyChanged          Reason = "POLICY_CHANGED"
	ReasonResyncRequired         Reason = "RESYNC_REQUIRED"
)

// Error is the failure type returned by the events package, event transports
// and subscription streams. It carries a code, an optional reason and detail,
// and an optional wrapped cause. Construct it with Failure, FailureWithReason,
// Failf, Cancelled or DependencyRefresh.
type Error struct {
	code           ErrorCode
	reason         Reason
	detail         string
	cause          error
	retainSnapshot bool
}

// Error returns the code, then the reason, detail and cause when present.
func (failure *Error) Error() string {
	if failure == nil {
		return ""
	}
	message := string(failure.code)
	if failure.reason != "" {
		message += " " + string(failure.reason)
	}
	if failure.detail != "" {
		message += ": " + failure.detail
	}
	if failure.cause != nil {
		message += ": " + failure.cause.Error()
	}
	return message
}

// Code returns the failure's code, or the empty code for a nil Error.
func (failure *Error) Code() ErrorCode {
	if failure == nil {
		return ""
	}
	return failure.code
}

// Reason returns the failure's reason, or the empty reason when it has none.
func (failure *Error) Reason() Reason {
	if failure == nil {
		return ""
	}
	return failure.reason
}

// Detail returns the human-readable detail, or the empty string when it has
// none.
func (failure *Error) Detail() string {
	if failure == nil {
		return ""
	}
	return failure.detail
}

// Is reports whether target is an *Error with the same code, so errors.Is
// matches on code alone and ignores reason and detail.
func (failure *Error) Is(target error) bool {
	other, ok := target.(*Error)
	return ok && failure != nil && other != nil && failure.code == other.code
}

// Unwrap returns the wrapped cause, such as the context error of a cancelled
// stream, or nil.
func (failure *Error) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.cause
}

// Failure returns an *Error with code and no reason or detail.
func Failure(code ErrorCode) error { return &Error{code: code} }

// FailureWithReason returns an *Error with code, reason and detail.
func FailureWithReason(code ErrorCode, reason Reason, detail string) error {
	return &Error{code: code, reason: reason, detail: detail}
}

// DependencyRefresh returns a CodeSubscriptionResync failure with reason
// ReasonDependencyChanged whose subscriber's read authority is unchanged, so a
// client may keep showing its last result, marked stale, until it has
// resubscribed and refetched. RetainsSnapshot reports true for it, and GraphQL
// adds retainSnapshot: true to the error's extensions.
func DependencyRefresh() error {
	return &Error{code: CodeSubscriptionResync, reason: ReasonDependencyChanged, retainSnapshot: true}
}

// ReasonOf returns the reason of the first *Error in err's chain, and false
// when there is no *Error or it has no reason.
func ReasonOf(err error) (Reason, bool) {
	var failure *Error
	if !errors.As(err, &failure) {
		return "", false
	}
	reason := failure.Reason()
	return reason, reason != ""
}

// RetainsSnapshot reports whether err wraps a failure built by
// DependencyRefresh.
func RetainsSnapshot(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure != nil && failure.retainSnapshot
}

// Cancelled returns a CodeSubscriptionCancelled failure that wraps cause,
// typically the context error that ended a subscribe or Recv call.
func Cancelled(cause error) error {
	return &Error{code: CodeSubscriptionCancelled, cause: cause}
}

// Failf builds a classified events failure that also names the field and the
// bound it violated. Classification stays code-only: Is, CodeOf and every
// caller that switches on ErrorCode are unaffected by the detail.
func Failf(code ErrorCode, format string, arguments ...any) error {
	return &Error{code: code, detail: fmt.Sprintf(format, arguments...)}
}

// CodeOf returns the code of the first *Error in err's chain, and false when
// err holds no *Error.
func CodeOf(err error) (ErrorCode, bool) {
	var failure *Error
	if !errors.As(err, &failure) || failure == nil {
		return "", false
	}
	return failure.code, true
}
