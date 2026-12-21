package events

import (
	"errors"
	"fmt"
)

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

type Error struct {
	code           ErrorCode
	reason         Reason
	detail         string
	cause          error
	retainSnapshot bool
}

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
func (failure *Error) Code() ErrorCode {
	if failure == nil {
		return ""
	}
	return failure.code
}
func (failure *Error) Reason() Reason {
	if failure == nil {
		return ""
	}
	return failure.reason
}
func (failure *Error) Detail() string {
	if failure == nil {
		return ""
	}
	return failure.detail
}
func (failure *Error) Is(target error) bool {
	other, ok := target.(*Error)
	return ok && failure != nil && other != nil && failure.code == other.code
}

func (failure *Error) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.cause
}

func Failure(code ErrorCode) error { return &Error{code: code} }

func FailureWithReason(code ErrorCode, reason Reason, detail string) error {
	return &Error{code: code, reason: reason, detail: detail}
}

func DependencyRefresh() error {
	return &Error{code: CodeSubscriptionResync, reason: ReasonDependencyChanged, retainSnapshot: true}
}

func ReasonOf(err error) (Reason, bool) {
	var failure *Error
	if !errors.As(err, &failure) {
		return "", false
	}
	reason := failure.Reason()
	return reason, reason != ""
}

func RetainsSnapshot(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure != nil && failure.retainSnapshot
}

func Cancelled(cause error) error {
	return &Error{code: CodeSubscriptionCancelled, cause: cause}
}

// Failf builds a classified events failure that also names the field and the
// bound it violated. Classification stays code-only: Is, CodeOf and every
// caller that switches on ErrorCode are unaffected by the detail.
func Failf(code ErrorCode, format string, arguments ...any) error {
	return &Error{code: code, detail: fmt.Sprintf(format, arguments...)}
}

func CodeOf(err error) (ErrorCode, bool) {
	var failure *Error
	if !errors.As(err, &failure) || failure == nil {
		return "", false
	}
	return failure.code, true
}
