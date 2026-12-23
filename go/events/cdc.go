package events

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/eleven-am/golem/go/golem"
)

// CDCAdapter feeds changes made outside golem, read from a database's source
// log, into the event outbox. Install adapters through the application
// Config's CDCAdapters; RunEventPublisher calls Run on each one with an emitter
// and keeps it running alongside the publisher. Identity must return the same
// valid CDCIdentity on every call, and its Provider must match the
// application's provider. CorrelatesGolemTransaction must return true for
// every source transaction golem itself committed, including the version stamp
// the emitter writes when it records a batch; an adapter that returns false
// for its own stamp receives it again as a new change, without end. Run
// should return when its context ends.
type CDCAdapter interface {
	Identity() CDCIdentity
	// CorrelatesGolemTransaction is an adapter-owned source-log decision. The
	// adapter knows how its SourceTransactionID/cursor map to transaction content;
	// core Golem never guesses from database clocks or unrelated IDs.
	CorrelatesGolemTransaction(context.Context, CDCCorrelationInput) (bool, error)
	Run(context.Context, CDCEmitter) error
}

// CDCCorrelationInput identifies one source transaction that the emitter asks
// an adapter to correlate with a golem write. Only the runtime constructs it.
type CDCCorrelationInput struct {
	sourceTransactionID string
	cursor              []byte
}

// RuntimeCDCCorrelationInput transfers validated, owned source identity into
// the installed adapter's required correlation capability.
func RuntimeCDCCorrelationInput(sourceTransactionID string, cursor []byte) CDCCorrelationInput {
	return CDCCorrelationInput{sourceTransactionID: sourceTransactionID, cursor: bytes.Clone(cursor)}
}

// SourceTransactionID returns the source log's identifier for the transaction.
func (input CDCCorrelationInput) SourceTransactionID() string { return input.sourceTransactionID }

// Cursor returns a copy of the source log position of the transaction.
func (input CDCCorrelationInput) Cursor() []byte { return bytes.Clone(input.cursor) }

// CDCEmitter records the changes of one source transaction in the outbox so
// the publisher delivers them as events. Emit validates the batch and fails
// with CodeCDCInvalid when it is malformed, or CodeCDCUnavailable when the
// context has ended or correlation fails. A batch the adapter correlates with
// a golem transaction is skipped: nothing is recorded or published. It is
// supplied to CDCAdapter.Run by the runtime.
type CDCEmitter interface {
	Emit(context.Context, CDCBatchInput) error
}

// CDCBatchInput is one source transaction handed to CDCEmitter.Emit.
// SourceTransactionID must be valid UTF-8 of 1 to
// MaximumCDCSourceTransactionBytes bytes. RecordedAt must be a non-zero UTC
// time with microsecond precision. Cursor may be empty and holds at most
// MaximumCDCCursorBytes. Changes holds 1 to MaximumCDCChangesPerTransaction
// entries, numbered by Ordinal from 1 in order. Emit copies the batch.
type CDCBatchInput struct {
	SourceTransactionID string
	RecordedAt          time.Time
	Cursor              []byte
	Changes             []CDCChangeInput
}

// CDCChangeInput is one changed row in a CDCBatchInput. Ordinal is its
// 1-based position in the batch and Model must be non-zero. A created change
// has only After, a deleted change has only Before, and an updated change has
// After and an optional Before; both images must belong to Model. Images carry
// the row's golem_version column like any other stored scalar.
type CDCChangeInput struct {
	Ordinal uint32
	Model   golem.ModelID
	Action  golem.EventAction
	Before  *golem.RuntimeModelRow
	After   *golem.RuntimeModelRow
}

// CDCIdentity names a CDC adapter. Name and Version must be 1 to
// MaximumCDCIdentityBytes bytes, start with a letter or digit and contain only
// letters, digits and ._+/- characters. Provider must be golem.SQLite or
// golem.PostgreSQL. The identity is part of the derived event and causation
// identifiers of every change the adapter emits.
type CDCIdentity struct {
	Name     string
	Version  string
	Provider golem.Provider
}

const (
	MaximumCDCAdapters               = 64
	MaximumCDCChangesPerTransaction  = 4096
	MaximumCDCCursorBytes            = 1 << 20
	MaximumCDCSourceTransactionBytes = 4096
	MaximumCDCIdentityBytes          = 128
)

var canonicalCDCIdentity = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/\-]*$`)

// ValidateCDCIdentity reports whether identity meets the CDCIdentity rules,
// returning an error with CodeCDCInvalid that names the defect when it does
// not.
func ValidateCDCIdentity(identity CDCIdentity) error {
	if detail := cdcIdentityDefect(identity); detail != "" {
		return Failf(CodeCDCInvalid, "%s", detail)
	}
	return nil
}

func cdcIdentityDefect(identity CDCIdentity) string {
	for _, field := range []struct{ name, value string }{
		{"Name", identity.Name},
		{"Version", identity.Version},
	} {
		if len(field.value) == 0 {
			return field.name + " must not be empty"
		}
		if len(field.value) > MaximumCDCIdentityBytes {
			return fmt.Sprintf("%s must not exceed %d bytes", field.name, MaximumCDCIdentityBytes)
		}
		if !canonicalCDCIdentity.MatchString(field.value) {
			return field.name + " must match " + canonicalCDCIdentity.String()
		}
	}
	if identity.Provider != golem.SQLite && identity.Provider != golem.PostgreSQL {
		return fmt.Sprintf("Provider must be %q or %q", golem.SQLite, golem.PostgreSQL)
	}
	return ""
}

// CanonicalName returns the identity as "provider:name@version", or the empty
// string when the identity is invalid.
func (identity CDCIdentity) CanonicalName() string {
	if ValidateCDCIdentity(identity) != nil {
		return ""
	}
	return string(identity.Provider) + ":" + identity.Name + "@" + identity.Version
}

// ValidateCDCAdapters checks the adapters installed for an application on
// provider and returns their identities in order. It fails with
// CodeEventConfig when there are more than MaximumCDCAdapters, and with
// CodeCDCInvalid when an adapter is nil, has an invalid identity, declares a
// different provider, or repeats another adapter's canonical name.
func ValidateCDCAdapters(provider golem.Provider, adapters []CDCAdapter) ([]CDCIdentity, error) {
	if len(adapters) > MaximumCDCAdapters {
		return nil, Failf(CodeEventConfig, "adapters must not exceed %d entries, got %d", MaximumCDCAdapters, len(adapters))
	}
	identities := make([]CDCIdentity, len(adapters))
	seen := make(map[string]struct{}, len(adapters))
	for index, adapter := range adapters {
		if adapter == nil {
			return nil, Failf(CodeCDCInvalid, "adapters[%d] must not be nil", index)
		}
		identity := adapter.Identity()
		if detail := cdcIdentityDefect(identity); detail != "" {
			return nil, Failf(CodeCDCInvalid, "adapters[%d]: %s", index, detail)
		}
		if identity.Provider != provider {
			return nil, Failf(CodeCDCInvalid, "adapters[%d] declares a Provider that does not match the runtime provider", index)
		}
		canonical := identity.CanonicalName()
		if _, exists := seen[canonical]; exists {
			return nil, Failf(CodeCDCInvalid, "adapters[%d] repeats the canonical identity of an earlier adapter", index)
		}
		seen[canonical] = struct{}{}
		identities[index] = identity
	}
	return identities, nil
}

// CDCAdapterCapabilities validates adapters as ValidateCDCAdapters does and
// returns their canonical names in order, with true when at least one adapter
// is installed, meaning writes made outside golem are observed.
func CDCAdapterCapabilities(provider golem.Provider, adapters []CDCAdapter) ([]string, bool, error) {
	identities, err := ValidateCDCAdapters(provider, adapters)
	if err != nil {
		return nil, false, err
	}
	names := make([]string, len(identities))
	for index, identity := range identities {
		names[index] = identity.CanonicalName()
	}
	return names, len(names) != 0, nil
}
