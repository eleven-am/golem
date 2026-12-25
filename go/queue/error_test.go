package queue

import (
	"errors"
	"fmt"
	"testing"
)

var errSentinel = errors.New("sentinel cause")

type customCause struct{ Reason string }

func (cause *customCause) Error() string { return "custom " + cause.Reason }

func TestFailKeepsTheWrappedCauseForErrorsIs(t *testing.T) {
	err := Fail(CodeStoreFailure, "inspect job %s: %w", "job-1", errSentinel)
	if !errors.Is(err, errSentinel) {
		t.Fatalf("errors.Is lost the cause of %v", err)
	}
}

func TestFailKeepsTheWrappedCauseForErrorsAs(t *testing.T) {
	err := Fail(CodeStoreFailure, "list jobs: %w", &customCause{Reason: "busy"})
	var cause *customCause
	if !errors.As(err, &cause) || cause.Reason != "busy" {
		t.Fatalf("errors.As lost the cause of %v", err)
	}
}

func TestFailKeepsEveryWrappedCause(t *testing.T) {
	other := &customCause{Reason: "second"}
	err := Fail(CodeStoreFailure, "close: %w; release: %w", errSentinel, other)
	var cause *customCause
	if !errors.Is(err, errSentinel) || !errors.As(err, &cause) || cause.Reason != "second" {
		t.Fatalf("a wrapped cause is unreachable behind %v", err)
	}
}

func TestCodeOfSeesAFailThroughAnotherWrapper(t *testing.T) {
	err := fmt.Errorf("open: %w", Fail(CodeStoreFailure, "create storage: %w", errSentinel))
	code, ok := CodeOf(err)
	if !ok || code != CodeStoreFailure {
		t.Fatalf("CodeOf = %q, %v", code, ok)
	}
	if !errors.Is(err, errSentinel) {
		t.Fatalf("errors.Is lost the cause of %v", err)
	}
}

func TestFailWithoutAWrappedErrorHasNoCause(t *testing.T) {
	err := Fail(CodeConfigInvalid, "job type %q has no handler", "x")
	var cause *customCause
	if errors.As(err, &cause) {
		t.Fatalf("errors.As found a cause behind %v", err)
	}
	if errors.Is(err, errSentinel) {
		t.Fatal("errors.Is matched an unrelated sentinel")
	}
}

func TestFailErrorTextIsTheCodeAndTheFormattedText(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"wrapped", Fail(CodeStoreFailure, "inspect job %s: %w", "job-1", errSentinel), "QUEUE_STORE_FAILURE: inspect job job-1: sentinel cause"},
		{"plain", Fail(CodeJobNotFound, "job %s is absent", "job-2"), "QUEUE_JOB_NOT_FOUND: job job-2 is absent"},
		{"verbatim", Fail(CodeConfigInvalid, "%w", errSentinel), "QUEUE_CONFIG_INVALID: sentinel cause"},
	}
	for _, test := range cases {
		if got := test.err.Error(); got != test.want {
			t.Errorf("%s: Error() = %q, want %q", test.name, got, test.want)
		}
	}
}
