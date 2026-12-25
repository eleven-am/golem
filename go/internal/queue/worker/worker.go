// Package worker runs registered job handlers against a durable job store. It
// claims within its free capacity, heartbeats the lease it was given, and
// records every outcome through the store's fenced transitions.
package worker

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eleven-am/golem/go/golem"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	"github.com/eleven-am/golem/go/queue"
)

// ErrLeaseLost is the handler cancellation cause when a fenced renewal is
// refused, or when renewals keep failing until the lease has expired.
// The job now belongs to another worker and this handler's outcome is discarded.
var ErrLeaseLost = errors.New("QUEUE_LEASE_LOST: the job lease was lost")

// ErrCanceled is the handler cancellation cause when durable cancellation is
// observed on a heartbeat.
var ErrCanceled = errors.New("QUEUE_CANCELED: cancellation was requested")

var errHandlerPanic = errors.New("QUEUE_HANDLER_PANIC: handler panicked")
var errShutdown = errors.New("QUEUE_SHUTDOWN: the worker shutdown grace expired")

const (
	codeRetry             = "retry"
	codeTerminal          = "terminal"
	codeCanceled          = "canceled"
	codeAttemptsExhausted = queueprovider.CodeAttemptsExhausted
	codePanic             = "handler_panic"
	retentionQueueType    = "retention"
	schemaQueueType       = "schema"
)

// Worker claims and executes registered job types. One Worker owns one Run at a
// time; a second concurrent Run is refused rather than sharing capacity.
type Worker struct {
	store                 queueprovider.Store
	registry              *queue.Registry
	claimGroups           []claimGroup
	claimOffset           [2]int
	limits                queue.Limits
	provider              golem.Provider
	observer              observe.Observer
	fail                  *FailHook
	wake                  chan struct{}
	running               atomic.Bool
	mutex                 sync.Mutex
	active                int
	normalActive          int
	interactiveAdmissions int
	inflight              map[string]int

	dispatchLock chan struct{}
	plan         *activePlan
}

type claimGroup struct {
	registrations []queue.Registration
	resource      *queueprovider.ClaimResource
}

// New binds a registry to a durable store. Every refusal is CodeConfigInvalid
// and happens before any background work exists.
func New(store queueprovider.Store, registry *queue.Registry, limits queue.Limits, provider golem.Provider, observer observe.Observer, fail *FailHook, resources ...queue.Resource) (*Worker, error) {
	if store == nil {
		return nil, queue.Fail(queue.CodeConfigInvalid, "durable job store is required")
	}
	if registry == nil {
		return nil, queue.Fail(queue.CodeConfigInvalid, "job registry is required")
	}
	registrations := registry.Registrations()
	if len(registrations) == 0 {
		return nil, queue.Fail(queue.CodeConfigInvalid, "job registry declares no job types")
	}
	if len(registrations) > queueprovider.MaximumClaimTypes {
		return nil, queue.Fail(queue.CodeConfigInvalid, "job registry declares more than %d job types", queueprovider.MaximumClaimTypes)
	}
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	resolved := limits.Resolved()
	resolved.LeaseDuration = resolved.LeaseDuration.Truncate(time.Microsecond)
	if resolved.ClaimBatch > queueprovider.MaximumClaimJobs {
		return nil, queue.Fail(queue.CodeConfigInvalid, "ClaimBatch is above %d", queueprovider.MaximumClaimJobs)
	}
	claimGroups, err := normalizeClaimGroups(registrations, resources)
	if err != nil {
		return nil, err
	}
	worker := &Worker{
		store:       store,
		registry:    registry,
		claimGroups: claimGroups,
		limits:      resolved,
		provider:    provider,
		observer:    observer,
		fail:        fail,
		wake:        make(chan struct{}, 1),
		inflight:    make(map[string]int, len(registrations)),

		dispatchLock: make(chan struct{}, 1),
	}
	worker.plan = worker.initialPlan(registrations)
	return worker, nil
}

func normalizeClaimGroups(registrations []queue.Registration, resources []queue.Resource) ([]claimGroup, error) {
	normalized := make([]queueprovider.ClaimResource, 0, len(resources))
	resourceNames := make(map[string]struct{}, len(resources))
	typeOwners := make(map[string]string)
	registered := make(map[string]struct{}, len(registrations))
	for _, registration := range registrations {
		registered[registration.Type] = struct{}{}
	}
	for _, resource := range resources {
		if resource.Concurrency <= 0 {
			return nil, queue.Fail(queue.CodeConfigInvalid, "resource %q concurrency must be positive", resource.Name)
		}
		plan := queueprovider.ClaimResource{
			Name:        resource.Name,
			Concurrency: int64(resource.Concurrency),
			Costs:       make(map[string]int64, len(resource.Costs)),
		}
		for name, cost := range resource.Costs {
			if _, exists := registered[name]; !exists {
				return nil, queue.Fail(queue.CodeConfigInvalid, "resource %q names unregistered job type %q", resource.Name, name)
			}
			if cost <= 0 {
				return nil, queue.Fail(queue.CodeConfigInvalid, "resource %q cost for %q must be positive", resource.Name, name)
			}
			plan.Costs[name] = int64(cost)
		}
		if err := queueprovider.ValidateClaimResource(plan); err != nil {
			return nil, queue.Fail(queue.CodeConfigInvalid, "resource %q is invalid: %w", resource.Name, err)
		}
		if _, exists := resourceNames[plan.Name]; exists {
			return nil, queue.Fail(queue.CodeConfigInvalid, "resource %q is repeated", plan.Name)
		}
		resourceNames[plan.Name] = struct{}{}
		for name := range plan.Costs {
			if owner, exists := typeOwners[name]; exists {
				return nil, queue.Fail(queue.CodeConfigInvalid, "job type %q belongs to resources %q and %q", name, owner, plan.Name)
			}
			typeOwners[name] = plan.Name
		}
		normalized = append(normalized, plan)
	}
	groups := make([]claimGroup, 0, len(normalized)+1)
	unpooled := claimGroup{}
	for _, registration := range registrations {
		if _, pooled := typeOwners[registration.Type]; !pooled {
			unpooled.registrations = append(unpooled.registrations, registration)
		}
	}
	if len(unpooled.registrations) != 0 {
		groups = append(groups, unpooled)
	}
	for index := range normalized {
		plan := &normalized[index]
		group := claimGroup{resource: plan}
		for _, registration := range registrations {
			if _, exists := plan.Costs[registration.Type]; exists {
				group.registrations = append(group.registrations, registration)
			}
		}
		if len(group.registrations) != 0 {
			groups = append(groups, group)
		}
	}
	return groups, nil
}

// Wake nudges an idle worker to claim without waiting for the poll interval. It
// never blocks and coalesces concurrent nudges into one.
func (worker *Worker) Wake() {
	if worker == nil {
		return
	}
	select {
	case worker.wake <- struct{}{}:
	default:
	}
}
