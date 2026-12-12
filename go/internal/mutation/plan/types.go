package plan

import (
	"github.com/eleven-am/golem/go/golem"
	mutationbind "github.com/eleven-am/golem/go/internal/mutation/bind"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	"github.com/eleven-am/golem/go/internal/policy/classify"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	policyruntime "github.com/eleven-am/golem/go/internal/policy/runtime"
	"github.com/eleven-am/golem/go/internal/policy/schema"
)

// PolicySet is the narrow execution-scoped policy capability consumed by the
// planner. *policy/runtime.Set is the production implementation.
type PolicySet interface {
	GenerationDigest() golem.SchemaDigest
	Provider() policyir.Provider
	Policy(policyir.ModelID) (policyir.Policy, bool)
}

var _ PolicySet = (*policyruntime.Set)(nil)

type grantRecorder interface {
	RecordGrant(policyir.ModelID, policyir.Action, *policyir.FieldID)
}

// RecordGrant reports one authorisation decision to a policy set that tracks
// which writes depend on an operation's Within grants.
func RecordGrant(policies PolicySet, model policyir.ModelID, action policyir.Action, field *policyir.FieldID) {
	if recorder, ok := policies.(grantRecorder); ok {
		recorder.RecordGrant(model, action, field)
	}
}

// Classifier is injectable only so ordering and fail-closed behavior can be
// proven without a provider. The default delegates to policy/classify.Fields.
type Classifier interface {
	Fields(classify.Request) (classify.Plan, error)
}

type defaultClassifier struct{}

func (defaultClassifier) Fields(request classify.Request) (classify.Plan, error) {
	return classify.Fields(request)
}

// HookInventory is generated model metadata, not executable hook code. Upsert
// chooses exactly one branch inventory; there is deliberately no upsert hook.
type HookInventory struct {
	Create     []mutationir.HookPhase
	Update     []mutationir.HookPhase
	Delete     []mutationir.HookPhase
	UpdateMany []mutationir.HookPhase
	DeleteMany []mutationir.HookPhase
}

// RootRequest is the complete bound input to root scalar planning. Nested
// relation nodes are a later P4-C slice. Exactly the operation-appropriate
// target, predicate, and scalar inputs must be supplied.
type RootRequest struct {
	Stance    mutationir.Stance
	Operation mutationir.Operation
	Model     policyir.ModelID

	Registry *schema.Registry
	Policies PolicySet

	Target    *mutationbind.BoundTarget
	Predicate *policyir.Condition
	Create    *mutationbind.ScalarInput
	Update    *mutationbind.ScalarInput

	Result mutationir.ImageRequirements
	Hooks  HookInventory

	// AuthorizedRuntimeFields are relation-owned correlation fields injected by
	// the nested compiler. They require the parent action's field grant even
	// though they are not caller-authored scalar values. Application defaults
	// deliberately never enter this inventory.
	AuthorizedRuntimeFields []policyir.FieldID
	// ConcurrencyPrecheck asks the caller-update planner for one complete locked
	// scalar snapshot and field grants for every field a before hook may author.
	// It is valid only for the explicit optimistic-concurrency runtime kernel.
	ConcurrencyPrecheck bool
	ReadRelationDepth   int
	DependencyEvidence  bool

	Retry  mutationir.RetryClass
	Bounds mutationir.StatementBounds

	Classifier Classifier

	// facts is derived by BuildRoot from Registry and Operation. It is
	// unexported so durable fact capture cannot be re-decided, disabled, or
	// re-spelled at a call site.
	facts factInventory
}
