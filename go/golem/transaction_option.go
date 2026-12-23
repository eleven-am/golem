package golem

import "fmt"

// IsolationLevel is the isolation level of a transaction: ReadCommitted or
// Serializable. On SQLite every transaction is already serializable, and the
// level changes nothing.
type IsolationLevel string

const (
	ReadCommitted IsolationLevel = "read_committed"
	Serializable  IsolationLevel = "serializable"
)

const maxTransactionAttempts = 10

// TransactionOption configures the Transaction method of a generated Caller or
// System. It is created by Isolation or RetryConflicts.
type TransactionOption interface {
	applyTransactionOption(*transactionSettings) error
}

type transactionSettings struct {
	isolation    IsolationLevel
	attempts     int
	isolationSet bool
	attemptsSet  bool
}

type isolationOption IsolationLevel

func (option isolationOption) applyTransactionOption(settings *transactionSettings) error {
	level := IsolationLevel(option)
	if level != ReadCommitted && level != Serializable {
		return fmt.Errorf("P4_TRANSACTION_OPTION: isolation level %q is not supported", string(level))
	}
	if settings.isolationSet {
		return fmt.Errorf("P4_TRANSACTION_OPTION: isolation is set more than once")
	}
	settings.isolation, settings.isolationSet = level, true
	return nil
}

type retryConflictsOption int

func (option retryConflictsOption) applyTransactionOption(settings *transactionSettings) error {
	attempts := int(option)
	if attempts < 1 || attempts > maxTransactionAttempts {
		return fmt.Errorf("P4_TRANSACTION_OPTION: retry attempts must be between 1 and %d, got %d", maxTransactionAttempts, attempts)
	}
	if settings.attemptsSet {
		return fmt.Errorf("P4_TRANSACTION_OPTION: retry attempts are set more than once")
	}
	settings.attempts, settings.attemptsSet = attempts, true
	return nil
}

// Isolation sets the transaction's isolation level. Only ReadCommitted and
// Serializable are accepted; any other level, or setting the level twice, makes
// Transaction fail before the callback runs. When the option is omitted, the
// runtime chooses the level, normally ReadCommitted.
func Isolation(level IsolationLevel) TransactionOption {
	return isolationOption(level)
}

// RetryConflicts runs the transaction callback up to attempts times in all,
// starting a new transaction only after a CONFLICT error. attempts must be from
// 1 to 10 and may be set once; otherwise Transaction fails before the callback
// runs. Without this option the callback runs exactly once. The callback must
// be safe to run again.
func RetryConflicts(attempts int) TransactionOption {
	return retryConflictsOption(attempts)
}

// RuntimeTransactionOptions resolves options into an isolation level and
// attempt count, defaulting to ReadCommitted and one attempt. It fails on a
// nil, unsupported or repeated option. Applications do not call it directly.
func RuntimeTransactionOptions(options []TransactionOption) (IsolationLevel, int, error) {
	return RuntimeTransactionOptionsWithDefault(options, ReadCommitted)
}

// RuntimeTransactionOptionsWithDefault preserves an explicitly authored
// isolation option while allowing the runtime's transaction owner to select
// the isolation used when that option is omitted.
func RuntimeTransactionOptionsWithDefault(options []TransactionOption, defaultIsolation IsolationLevel) (IsolationLevel, int, error) {
	if defaultIsolation != ReadCommitted && defaultIsolation != Serializable {
		return "", 0, fmt.Errorf("P4_TRANSACTION_OPTION: default isolation level %q is not supported", string(defaultIsolation))
	}
	settings := transactionSettings{isolation: defaultIsolation, attempts: 1}
	for index, option := range options {
		if option == nil {
			return "", 0, fmt.Errorf("P4_TRANSACTION_OPTION: option %d is nil", index)
		}
		if err := option.applyTransactionOption(&settings); err != nil {
			return "", 0, err
		}
	}
	return settings.isolation, settings.attempts, nil
}
