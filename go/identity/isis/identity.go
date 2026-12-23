package isis

import (
	"slices"
	"strings"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
)

// Identity is a verified isis caller, independent of the application's own
// user model.
type Identity struct {
	// Issuer is the issuer URL that verified the credential.
	Issuer string
	// Subject is the caller's stable isis id. Issuer and Subject together
	// identify the caller; use them, not Email, to link application users.
	Subject string
	// Machine reports a service or client-credentials caller rather than a
	// person.
	Machine bool
	// Session reports a browser session credential, which carries no OAuth
	// scopes of its own.
	Session bool
	// ClientID is the OAuth client the credential was issued to.
	ClientID string
	// Scopes are the OAuth scopes the credential grants.
	Scopes []string
	// Groups are the caller's groups linked to this application.
	Groups []string
	// GroupsStated reports whether the credential stated groups at all. When
	// false, Groups is empty because the claim was absent, not because the
	// caller belongs to no group.
	GroupsStated bool
	// Email is the caller's email address, or empty for machines.
	Email string
	// EmailVerified reports whether isis verified Email.
	EmailVerified bool
	// Name is the caller's display name, or the service name for machines.
	Name string
	// Expires is when the credential stops being valid.
	Expires time.Time
}

// AuditID returns "issuer#subject", a stable caller identity suitable for an
// audit record or Golem's AuditPrincipal.
func (identity Identity) AuditID() string {
	return identity.Issuer + "#" + identity.Subject
}

// HasScope reports whether the credential grants scope.
func (identity Identity) HasScope(scope string) bool {
	return slices.Contains(identity.Scopes, scope)
}

// HasGroup reports whether the caller belongs to group.
func (identity Identity) HasGroup(group string) bool {
	return slices.Contains(identity.Groups, group)
}

func identityOf(issuer string, machineSuffix string, caller sdk.Caller) Identity {
	identity := Identity{
		Issuer:       issuer,
		Subject:      caller.Subject,
		Machine:      caller.Kind == sdk.SubjectService || (machineSuffix != "" && strings.HasSuffix(caller.Subject, machineSuffix)),
		Session:      caller.Credential == sdk.CredentialSession,
		ClientID:     caller.ClientID,
		Scopes:       slices.Clone(caller.Scopes),
		Groups:       slices.Clone(caller.Groups),
		GroupsStated: caller.GroupsStated,
		Expires:      caller.Expires,
	}
	switch {
	case caller.Person != nil:
		identity.Email = caller.Person.Email
		identity.EmailVerified = caller.Person.EmailVerified
		identity.Name = caller.Person.Name
	case caller.Service != nil:
		identity.Name = caller.Service.Name
	}
	return identity
}
