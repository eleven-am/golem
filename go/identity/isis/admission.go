package isis

import (
	"context"
	"fmt"
	"time"

	"github.com/eleven-am/golem/go/identity/isis/capability"
)

// Admission decides which verified callers an application admits and which
// capabilities each one holds. A caller is offered capabilities by its
// credential, Session for a browser session and Scopes for any other
// credential, and keeps those whose Requirements it meets. An Admission must
// have Scopes: the zero Admission is invalid.
type Admission struct {
	// RequiredGroup refuses callers that are not in it. A credential that
	// does not state groups is refused too. Empty disables the check.
	RequiredGroup string
	// AllowMachines admits service and client-credentials callers. When
	// false they are refused.
	AllowMachines bool
	// Session is offered to a browser session, a gate assertion whose
	// credential is session, within its entitlement: the assertion's scopes
	// are the user's entitlement on the application, and a session is offered
	// the capabilities of Session that the ScopeGrants of those scopes supply.
	// Every capability in Session must therefore be supplied by some
	// ScopeGrant. Empty refuses session credentials. Gate assertions for a
	// personal key or an OAuth token are not sessions and are never offered
	// Session.
	Session capability.Set
	// Scopes are offered to every credential that is not a session: an
	// access token, or a gate assertion for a personal key or an OAuth token,
	// is offered the capabilities of every entry whose Scope it holds. They
	// also bound what a session is offered from Session, so an Admission
	// needs at least one. Each Scope may appear once.
	Scopes []ScopeGrant
	// Requirements withhold offered capabilities from callers that do not
	// meet them, for session and token credentials alike.
	Requirements []Requirement
	// IsOwner reports whether the caller is an owner in the application's
	// own records. It is required when a Requirement is OwnerOnly. Admit
	// calls it at most once per caller, and only when the caller was offered
	// an owner-only capability and met the group of every Requirement on it.
	// An error refuses the caller: with 403 through Bind when it wraps
	// ErrDenied, otherwise with 500.
	IsOwner func(ctx context.Context, identity Identity) (bool, error)
}

// Decision is the outcome of admitting one verified caller.
type Decision struct {
	// Identity is the verified caller. It is the zero Identity when
	// Authenticated is false.
	Identity Identity
	// Authenticated is false for an anonymous request admitted by a Binding
	// with AllowAnonymous.
	Authenticated bool
	// Capabilities are the capabilities the caller holds. They are never
	// empty for an authenticated caller and always empty for an anonymous
	// one. Bind does not enforce them: carry them into the principal and the
	// actor, and check them in policy.
	Capabilities capability.Set
	// Deadline is when the request's authentication expires. Bind sets it as
	// the request context's deadline.
	Deadline time.Time
}

// Admit decides whether identity is admitted and which capabilities it
// holds. It returns an error wrapping ErrDenied for a machine without
// AllowMachines, a caller outside RequiredGroup, or a caller left with no
// capability. A failure of IsOwner is returned wrapped, so errors.Is sees
// what IsOwner returned. An invalid Admission gives an error wrapping
// ErrConfig. ctx is passed to IsOwner.
func (admission Admission) Admit(ctx context.Context, identity Identity) (Decision, error) {
	if err := admission.validate(); err != nil {
		return Decision{}, err
	}
	if err := admission.checkCaller(identity); err != nil {
		return Decision{}, err
	}
	offered := admission.offeredTo(identity)
	withheld, err := admission.withheld(ctx, identity, offered)
	if err != nil {
		return Decision{}, err
	}
	held := offered &^ withheld
	if held == 0 {
		return Decision{}, fmt.Errorf("%w: caller holds no capability", ErrDenied)
	}
	return Decision{Identity: identity, Authenticated: true, Capabilities: held}, nil
}

func (admission Admission) checkCaller(identity Identity) error {
	if identity.Machine && !admission.AllowMachines {
		return fmt.Errorf("%w: machine callers are not admitted", ErrDenied)
	}
	if admission.RequiredGroup != "" && !identity.HasGroup(admission.RequiredGroup) {
		return fmt.Errorf("%w: caller is not in group %q", ErrDenied, admission.RequiredGroup)
	}
	return nil
}

func (admission Admission) offeredTo(identity Identity) capability.Set {
	var granted capability.Set
	for _, grant := range admission.Scopes {
		if identity.HasScope(grant.Scope) {
			granted |= grant.Capabilities
		}
	}
	if identity.Session {
		return admission.Session & granted
	}
	return granted
}

func (admission Admission) withheld(ctx context.Context, identity Identity, offered capability.Set) (capability.Set, error) {
	var outsideGroup, ownerOnly capability.Set
	for _, requirement := range admission.Requirements {
		if !requirement.groupHolds(identity) {
			outsideGroup |= requirement.Capabilities
		}
		if requirement.OwnerOnly {
			ownerOnly |= requirement.Capabilities
		}
	}
	awaitingOwnership := offered & ownerOnly &^ outsideGroup
	if awaitingOwnership == 0 {
		return outsideGroup, nil
	}
	owner, err := admission.IsOwner(ctx, identity)
	if err != nil {
		return 0, ownershipError{cause: err}
	}
	if owner {
		return outsideGroup, nil
	}
	return outsideGroup | awaitingOwnership, nil
}
