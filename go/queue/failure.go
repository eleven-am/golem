package queue

import (
	"encoding/json"
	"time"
)

// FailureCode is the safe reason a job failed for good, passed to an
// OnJobFailed callback in Failure.Code. It never carries handler error text.
type FailureCode string

const (
	FailureTerminal          FailureCode = "terminal"
	FailureAttemptsExhausted FailureCode = "attempts_exhausted"
	FailurePayloadInvalid    FailureCode = "payload_invalid"
)

// Failure describes a job of type T that failed for the last time. It is
// passed to the OnJobFailed callback, which runs in the transaction that marks
// the job failed. Code is FailureTerminal when the handler returned a Terminal
// error, FailureAttemptsExhausted when its attempts ran out, and
// FailurePayloadInvalid when the stored payload no longer decodes into T, in
// which case Payload is the zero value. Attempt is the last attempt made.
type Failure[T any] struct {
	ID          JobID
	Priority    Priority
	Payload     T
	Code        FailureCode
	Attempt     int
	MaxAttempts int
	EnqueuedAt  time.Time
}

// Name returns the job type's registered name.
func (jobType Type[T]) Name() string {
	return jobType.name
}

// DecodeFailure builds the Failure passed to an OnJobFailed callback from the
// job's metadata and stored payload, replacing code with FailurePayloadInvalid
// when the payload does not decode. It is called by the golem runtime;
// applications do not call it directly.
func (jobType Type[T]) DecodeFailure(meta Meta, payload []byte, code FailureCode) Failure[T] {
	failure := Failure[T]{ID: meta.ID, Priority: meta.Priority, Code: code, Attempt: meta.Attempt, MaxAttempts: meta.MaxAttempts, EnqueuedAt: meta.EnqueuedAt}
	var value T
	if err := json.Unmarshal(payload, &value); err != nil {
		failure.Code = FailurePayloadInvalid
		return failure
	}
	failure.Payload = value
	return failure
}
