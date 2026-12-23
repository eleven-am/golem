package queue

import "time"

// Plan is a live change to a running queue worker, applied with the
// application's ReconfigureQueue. It states only what it changes: a zero
// Concurrency or ClaimBatch, and any job type or resource it leaves out, keeps
// the active value. MaxConcurrent caps the handlers of a registered job type
// in this process, where 0 means uncapped; Capacities sets the fleet-wide
// capacity of a configured resource. A negative value, an unregistered type,
// an unknown resource, a ClaimBatch above 256, a Concurrency not above
// Limits.ReservedInteractive or a capacity below a cost is refused with
// CodeConfigInvalid and changes nothing.
type Plan struct {
	Concurrency   int
	ClaimBatch    int
	MaxConcurrent map[string]int
	Capacities    map[string]int
}

// PlanStatus is the plan a queue worker is running, returned by
// ReconfigureQueue and QueuePlan. Generation starts at 1 and rises by one for
// every accepted plan; AppliedAt is the wall time it was accepted. The plan
// lives in the process and is not stored.
type PlanStatus struct {
	Generation    uint64
	Concurrency   int
	ClaimBatch    int
	MaxConcurrent map[string]int
	Capacities    map[string]int
	AppliedAt     time.Time
}
