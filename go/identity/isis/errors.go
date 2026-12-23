package isis

import "errors"

var (
	// ErrConfig reports an invalid Config or Admission. Open returns it for
	// the Config. Bind and Admit return it for an Admission that has no
	// Scopes, names an empty or repeated scope, has a ScopeGrant or
	// Requirement without capabilities, has a Requirement with neither Group
	// nor OwnerOnly or on a capability no ScopeGrant supplies, has a
	// capability in Session that no ScopeGrant supplies, or has an OwnerOnly
	// Requirement without IsOwner.
	ErrConfig = errors.New("isis: invalid configuration")
	// ErrNoCredential reports a request that presented no credential at all.
	ErrNoCredential = errors.New("isis: no credential presented")
	// ErrRejected reports a credential that failed verification, arrived from
	// an untrusted peer or carried a foreign Origin header.
	ErrRejected = errors.New("isis: credential rejected")
	// ErrDenied reports a verified caller that was refused: a machine without
	// AllowMachines, a caller outside RequiredGroup, a caller left with no
	// capability, or one the application refused. A Resolver or
	// Admission.IsOwner may wrap it to refuse a caller with 403.
	ErrDenied = errors.New("isis: access denied")
	// ErrUnavailable reports that the issuer's signing keys or the replay
	// protection could not be reached, so no decision could be made.
	ErrUnavailable = errors.New("isis: identity provider unavailable")
)

// ownershipError is a failure of Admission.IsOwner. It keeps the failure
// apart from the package's own refusals, so that an application error is
// never read as a rejected credential or an unreachable issuer.
type ownershipError struct {
	cause error
}

func (failure ownershipError) Error() string {
	return "isis: decide ownership: " + failure.cause.Error()
}

func (failure ownershipError) Unwrap() error {
	return failure.cause
}
