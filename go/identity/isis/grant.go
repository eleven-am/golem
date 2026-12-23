package isis

import (
	"fmt"

	"github.com/eleven-am/golem/go/identity/isis/capability"
)

// ScopeGrant offers Capabilities to a token credential that holds Scope.
type ScopeGrant struct {
	// Scope is the OAuth scope the token must hold. Required.
	Scope string
	// Capabilities are offered to a token holding Scope. Required.
	Capabilities capability.Set
}

func (grant ScopeGrant) validate() error {
	if grant.Scope == "" {
		return fmt.Errorf("%w: a ScopeGrant needs a Scope", ErrConfig)
	}
	if grant.Capabilities == 0 {
		return fmt.Errorf("%w: the grant for scope %q offers no capability", ErrConfig, grant.Scope)
	}
	return nil
}
