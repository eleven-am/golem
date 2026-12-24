package runtime

import (
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
)

// refuseVersionedNestedWrites returns the refusal of a versioned update or
// upsert whose frozen inputs carry nested relation writes, which have no
// per-row expectation, and nil when none does. An update passes its update
// input; an upsert passes its create and update inputs. Callers wrap a
// refusal in their own operation error.
func refuseVersionedNestedWrites(operation mutationir.Operation, inputs ...golem.FrozenMutationInput) error {
	for _, input := range inputs {
		if len(input.Relations()) == 0 {
			continue
		}
		if operation == mutationir.Upsert {
			return fmt.Errorf("versioned nested upsert requires an expectation for every written row")
		}
		return fmt.Errorf("versioned nested mutation requires an expectation for every written row")
	}
	return nil
}
