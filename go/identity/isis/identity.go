package isis

import (
	"strings"

	sdk "github.com/eleven-am/isis-sdk/go"
)

// Identity is a verified isis caller, independent of the application's own
// user model. Caller holds what isis stated about it; the other fields are
// what this package derives from that.
type Identity struct {
	// Issuer is the issuer URL that verified the credential.
	Issuer string
	// Machine reports a service or client-credentials caller rather than a
	// person: a service subject, or a subject ending in the configured
	// MachineSubjectSuffix.
	Machine bool
	// Session reports a browser session: a gate assertion in ModeGate whose
	// credential is session. Other gate assertions carry a personal key or an
	// OAuth token and are not sessions. An Authenticator never reports Session
	// in ModeResource, where an access token claiming it is rejected.
	Session bool
	// Picture is the person's picture URL from the isis profile, empty when
	// isis states none or the caller is a machine.
	Picture string
	// Caller is the verified caller as the isis SDK reports it: Subject, the
	// credential's ClientID and Scopes (a token's or personal key's scopes
	// or, for a session, the user's entitlement on the application), the
	// Groups assigned to this application, Expires, Person for a user and
	// Service for a machine, including the service's OwnerID, so that IsOwner
	// can recognise a service account by its owner. It also carries the Actor
	// of a delegated token, AuthTime, ACR, TokenID, and Caller.Claims for any
	// other verified claim. Issuer and Caller.Subject together identify the
	// caller; use them, not an email address, to link application users.
	Caller sdk.Caller
}

// AuditID returns "issuer#subject", a stable caller identity suitable for an
// audit record or Golem's AuditPrincipal.
func (identity Identity) AuditID() string {
	return identity.Issuer + "#" + identity.Caller.Subject
}

// HasScope reports whether the credential grants scope.
func (identity Identity) HasScope(scope string) bool {
	return identity.Caller.HasScope(scope)
}

// HasGroup reports whether the caller belongs to group. Only groups assigned
// to the application in isis are stated, so any other group is reported as
// not held.
func (identity Identity) HasGroup(group string) bool {
	return identity.Caller.HasGroup(group)
}

func identityOf(issuer string, machineSuffix string, caller sdk.Caller) Identity {
	identity := Identity{
		Issuer:  issuer,
		Machine: caller.Kind == sdk.SubjectService || (machineSuffix != "" && strings.HasSuffix(caller.Subject, machineSuffix)),
		Session: caller.Credential == sdk.CredentialSession,
		Caller:  caller,
	}
	if caller.Person != nil {
		identity.Picture = caller.Person.Picture
	}
	return identity
}
