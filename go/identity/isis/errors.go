package isis

import (
	"errors"
	"fmt"

	sdk "github.com/eleven-am/isis-sdk/go"
)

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
	// an untrusted peer, or is a browser session whose request carried a
	// foreign Origin header.
	ErrRejected = errors.New("isis: credential rejected")
	// ErrDenied reports a verified caller that was refused: a machine without
	// AllowMachines, a caller outside RequiredGroup, a token holding none of
	// the granted scopes, a caller left with no capability, or one the
	// application refused. A Resolver or
	// Admission.IsOwner may wrap it to refuse a caller with 403.
	ErrDenied = errors.New("isis: access denied")
	// ErrUnavailable reports that the issuer's signing keys, the replay
	// protection or token introspection could not be reached, so no decision
	// could be made. A misconfigured introspection client is reported the
	// same way.
	ErrUnavailable = errors.New("isis: identity provider unavailable")
)

// errSessionAccessToken rejects an access token that claims the session
// credential. Only the gate's signed assertion carries it, so such a token is
// an invalid credential and is never offered Admission.Session.
var errSessionAccessToken = fmt.Errorf("%w: an access token cannot carry the session credential", sdk.ErrInvalidToken)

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

// missingScopeError refuses a token credential that holds none of the
// Admission's granted scopes. granted lists those scopes in Admission order.
type missingScopeError struct {
	granted []string
}

// requested is the one scope a caller is told to request: the first granted
// scope, which alone is enough to be offered a capability. Naming every
// granted scope would read as all of them being required.
func (failure missingScopeError) requested() string {
	return failure.granted[0]
}

func (failure missingScopeError) Error() string {
	return fmt.Sprintf("%v: the token holds none of the granted scopes %q", ErrDenied, failure.granted)
}

func (failure missingScopeError) Unwrap() error {
	return ErrDenied
}
