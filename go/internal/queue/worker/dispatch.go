package worker

import (
	"context"
	"sync"
	"time"

	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

type cohort struct {
	types []string
	limit int
}

func (worker *Worker) dispatch(ctx, handlerContext context.Context, observer observe.Observer, handlers *sync.WaitGroup) (int, error) {
	select {
	case worker.dispatchLock <- struct{}{}:
		defer func() { <-worker.dispatchLock }()
	case <-ctx.Done():
		return 0, nil
	}
	plan := worker.currentPlan()
	// The bound applies to admissions by this continuously running worker,
	// across all its resource/type cohorts. It is not a fleet-wide order or
	// preemption promise. An occupied-slot retry spends no lane opportunity.
	lanes := [2]queue.Priority{queue.PriorityInteractive, queue.PriorityNormal}
	if worker.interactiveAdmissions >= 3 {
		lanes = [2]queue.Priority{queue.PriorityNormal, queue.PriorityInteractive}
	}
	claimed := 0
	for _, priority := range lanes {
		if worker.laneCapacity(plan, priority) <= 0 {
			continue
		}
		budget := plan.concurrency
		if priority == queue.PriorityNormal && worker.interactiveAdmissions > 0 {
			// With both lanes competing, one normal admission completes the
			// opportunity before interactive work gets its next three turns.
			// An empty interactive lane still permits a full normal batch.
			budget = 1
		}
		if priority == queue.PriorityInteractive {
			budget = 3 - worker.interactiveAdmissions
			if budget <= 0 {
				// Reserved slots can still execute interactive work while every
				// slot available to normal work remains occupied.
				budget = 1
			}
		}
		count, err := worker.dispatchLane(ctx, handlerContext, observer, handlers, plan, priority, budget)
		claimed += count
		if err != nil {
			return claimed, err
		}
		if priority == queue.PriorityNormal {
			// A complete normal pass is the promised opportunity, including
			// when every due normal job is blocked by its existing gates.
			worker.interactiveAdmissions = 0
		}
	}
	return claimed, nil
}

func (worker *Worker) dispatchLane(ctx, handlerContext context.Context, observer observe.Observer, handlers *sync.WaitGroup, plan *activePlan, priority queue.Priority, budget int) (int, error) {
	claimed := 0
	offset := worker.claimOffset[priority]
	// Flatten capped/uncapped resource cohorts so neither has permanent
	// precedence. Each lane retains its own next cohort across dispatches.
	cohorts := 2 * len(worker.claimGroups)
	for position := 0; position < cohorts && claimed < budget; position++ {
		index := (offset + position) % cohorts
		claimGroup := worker.claimGroups[index%len(worker.claimGroups)]
		group, ok := worker.cohort(claimGroup, index >= len(worker.claimGroups), plan)
		if !ok {
			continue
		}
		if capacity := worker.laneCapacity(plan, priority); group.limit > capacity {
			group.limit = capacity
		}
		if group.limit > budget-claimed {
			group.limit = budget - claimed
		}
		if group.limit <= 0 {
			break
		}
		claimedAt := time.Now()
		records, err := worker.store.Claim(ctx, queueprovider.ClaimOptions{Priority: int(priority), Types: group.types, Limit: group.limit, LeaseDuration: worker.limits.LeaseDuration, Resource: plan.resourceFor(claimGroup.resource)})
		if err != nil {
			return claimed, err
		}
		for _, record := range records {
			if ctx.Err() != nil {
				worker.release(ctx, observer, record)
				continue
			}
			claimed++
			worker.start(handlerContext, record, claimedAt, observer, handlers)
			if !record.Finalize && !record.CancelRequested {
				if priority == queue.PriorityInteractive {
					if worker.interactiveAdmissions < 3 {
						worker.interactiveAdmissions++
					}
				} else {
					worker.interactiveAdmissions = 0
				}
			}
			worker.claimOffset[priority] = (index + 1) % cohorts
		}
	}
	return claimed, nil
}

func (worker *Worker) laneCapacity(plan *activePlan, priority queue.Priority) int {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	free := plan.concurrency - worker.active
	if priority == queue.PriorityNormal {
		normal := plan.concurrency - worker.limits.ReservedInteractive - worker.normalActive
		if normal < free {
			free = normal
		}
	}
	return free
}

// cohort selects the job types with free capacity and the largest claim that
// cannot overrun any of them. Capacity is enforced here so a gated job is never
// leased and bounced back through the database.
func (worker *Worker) cohort(group claimGroup, capped bool, plan *activePlan) (cohort, bool) {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	limit := plan.concurrency - worker.active
	if limit > plan.claimBatch {
		limit = plan.claimBatch
	}
	if limit <= 0 {
		return cohort{}, false
	}
	var types []string
	for _, registration := range group.registrations {
		typeCap := plan.maxConcurrent[registration.Type]
		if (typeCap != 0) != capped {
			continue
		}
		if capped {
			remaining := typeCap - worker.inflight[registration.Type]
			if remaining <= 0 {
				continue
			}
			if remaining < limit {
				limit = remaining
			}
		}
		types = append(types, registration.Type)
	}
	if len(types) == 0 {
		return cohort{}, false
	}
	return cohort{types: types, limit: limit}, true
}
