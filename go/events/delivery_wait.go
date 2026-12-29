package events

import (
	"fmt"

	"github.com/eleven-am/golem/go/golem"
)

// DeliveryWaitError identifies a blocked or retired causation in a delivery wait.
type DeliveryWaitError struct {
	CausationID golem.CausationID
	Status      DeliveryStatus
	FailureCode DeliveryFailureCode
}

// Error reports the terminal status without exposing the causation's contents.
func (failure *DeliveryWaitError) Error() string {
	if failure.FailureCode != "" {
		return fmt.Sprintf("golem event delivery %s (%s)", failure.Status, failure.FailureCode)
	}
	return fmt.Sprintf("golem event delivery %s", failure.Status)
}
