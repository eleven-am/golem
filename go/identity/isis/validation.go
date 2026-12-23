package isis

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/identity/isis/capability"
)

func (admission Admission) validate() error {
	if len(admission.Scopes) == 0 {
		return fmt.Errorf("%w: the Admission has no Scopes; every capability, including those in Session, is offered through a ScopeGrant", ErrConfig)
	}
	for index, grant := range admission.Scopes {
		if err := grant.validate(); err != nil {
			return err
		}
		if slices.ContainsFunc(admission.Scopes[:index], func(earlier ScopeGrant) bool { return earlier.Scope == grant.Scope }) {
			return fmt.Errorf("%w: scope %q is granted twice", ErrConfig, grant.Scope)
		}
	}
	var offerable capability.Set
	for _, grant := range admission.Scopes {
		offerable |= grant.Capabilities
	}
	if admission.Session&^offerable != 0 {
		return fmt.Errorf("%w: Admission.Session offers a capability no ScopeGrant supplies; a session is offered only what the grants of its entitlement scopes supply, so that capability could never be offered", ErrConfig)
	}
	for _, requirement := range admission.Requirements {
		if err := requirement.validate(); err != nil {
			return err
		}
		if requirement.Capabilities&^offerable != 0 {
			return fmt.Errorf("%w: a Requirement guards a capability the Admission never offers", ErrConfig)
		}
		if requirement.OwnerOnly && admission.IsOwner == nil {
			return fmt.Errorf("%w: an OwnerOnly Requirement needs Admission.IsOwner", ErrConfig)
		}
	}
	return nil
}
