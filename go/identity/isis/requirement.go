package isis

import (
	"fmt"

	"github.com/eleven-am/golem/go/identity/isis/capability"
)

// Requirement states what a caller needs to keep Capabilities it was offered.
// A caller that fails it loses those capabilities and keeps the rest; a
// Requirement never refuses a caller on its own. When several Requirements
// name one capability, the caller must meet all of them to keep it.
type Requirement struct {
	// Capabilities are the capabilities this Requirement guards. Required.
	Capabilities capability.Set
	// Group is the isis group the caller must be in. A credential that does
	// not state groups fails it. Empty requires no group.
	Group string
	// OwnerOnly requires Admission.IsOwner to report the caller as an owner.
	OwnerOnly bool
}

func (requirement Requirement) validate() error {
	if requirement.Capabilities == 0 {
		return fmt.Errorf("%w: a Requirement guards no capability", ErrConfig)
	}
	if requirement.Group == "" && !requirement.OwnerOnly {
		return fmt.Errorf("%w: a Requirement needs a Group or OwnerOnly", ErrConfig)
	}
	return nil
}

func (requirement Requirement) groupHolds(identity Identity) bool {
	return requirement.Group == "" || identity.HasGroup(requirement.Group)
}
