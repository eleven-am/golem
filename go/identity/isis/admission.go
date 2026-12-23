package isis

import (
	"fmt"
	"time"
)

// Access is the level of access a Decision grants on a Surface.
type Access int

const (
	// AccessNone grants nothing.
	AccessNone Access = iota
	// AccessRead grants reads only.
	AccessRead
	// AccessReadWrite grants reads and writes.
	AccessReadWrite
)

// Surface is one entry point of the application, such as its GraphQL API or
// an MCP endpoint, with the scopes a token credential needs there.
type Surface struct {
	// Name identifies the surface in errors.
	Name string
	// ReadScope is the scope a token needs to read. Empty means a token needs
	// no scope to read.
	ReadScope string
	// WriteScope is the scope a token needs to write; holding it also grants
	// reads. Empty means a token that may read may also write.
	WriteScope string
	// SessionAccess is the access a browser session credential gets, since it
	// carries no scopes. AccessNone refuses session credentials here.
	SessionAccess Access
}

// GroupRole grants Role to callers in Group.
type GroupRole struct {
	// Group is the isis group name.
	Group string
	// Role is the application role it grants.
	Role string
}

// Admission decides which verified callers an application admits and with
// which role. The zero Admission admits every person and refuses machines.
type Admission struct {
	// RequiredGroup refuses callers that are not in it. A credential that
	// does not state groups is refused too. Empty disables the check.
	RequiredGroup string
	// Roles are checked in order; the first group the caller belongs to
	// decides its role.
	Roles []GroupRole
	// DefaultRole is the role of a caller whose stated groups match no entry
	// in Roles.
	DefaultRole string
	// AllowMachines admits service and client-credentials callers. When
	// false they are refused.
	AllowMachines bool
}

// Decision is the outcome of admitting one verified caller on one Surface.
type Decision struct {
	// Identity is the verified caller. It is the zero Identity when
	// Authenticated is false.
	Identity Identity
	// Authenticated is false for an anonymous request admitted by a Binding
	// with AllowAnonymous.
	Authenticated bool
	// Access is the access the caller has on the Surface. Bind does not
	// enforce it: carry it into the principal and refuse writes in policy
	// when it is AccessRead.
	Access Access
	// Role is the role the caller's groups grant.
	Role string
	// RoleStated reports whether Role is known. It is false when the
	// credential stated no groups, in which case the application should keep
	// the role it already holds for the caller rather than reset it.
	RoleStated bool
	// Deadline is when the request's authentication expires. Bind sets it as
	// the request context's deadline.
	Deadline time.Time
}

// Admit decides whether identity may use surface and with which role. It
// returns an error wrapping ErrDenied for a machine without AllowMachines, a
// caller outside RequiredGroup, or a caller with no access on surface.
func (admission Admission) Admit(identity Identity, surface Surface) (Decision, error) {
	if identity.Machine && !admission.AllowMachines {
		return Decision{}, fmt.Errorf("%w: machine callers are not admitted", ErrDenied)
	}
	if admission.RequiredGroup != "" && !identity.HasGroup(admission.RequiredGroup) {
		return Decision{}, fmt.Errorf("%w: caller is not in group %q", ErrDenied, admission.RequiredGroup)
	}
	access := surface.accessFor(identity)
	if access == AccessNone {
		return Decision{}, fmt.Errorf("%w: caller has no access to %s", ErrDenied, surface.Name)
	}
	role, stated := admission.roleFor(identity)
	return Decision{Identity: identity, Authenticated: true, Access: access, Role: role, RoleStated: stated}, nil
}

func (admission Admission) roleFor(identity Identity) (string, bool) {
	if !identity.GroupsStated {
		return "", false
	}
	for _, grant := range admission.Roles {
		if identity.HasGroup(grant.Group) {
			return grant.Role, true
		}
	}
	return admission.DefaultRole, true
}

func (surface Surface) accessFor(identity Identity) Access {
	if identity.Session {
		return surface.SessionAccess
	}
	grantsWrite := surface.WriteScope == "" || identity.HasScope(surface.WriteScope)
	grantsRead := surface.ReadScope == "" || identity.HasScope(surface.ReadScope) || (surface.WriteScope != "" && identity.HasScope(surface.WriteScope))
	switch {
	case grantsRead && grantsWrite:
		return AccessReadWrite
	case grantsRead:
		return AccessRead
	default:
		return AccessNone
	}
}
