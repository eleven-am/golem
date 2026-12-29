package instanceextensions

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	providerapi "github.com/eleven-am/golem/go/provider"
	golemruntime "github.com/eleven-am/golem/go/runtime"
)

type Principal struct{ ID string }
type Actor struct{ ID, Label string }

func Configuration(database *providerapi.Database, handlers *Handlers, limits golemruntime.ReadLimits, transport events.EventTransport) Config[Principal] {
	return Config[Principal]{Database: database, Extensions: ExtensionReceivers{Handlers: handlers}, ReadLimits: limits, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(_ context.Context, principal Principal) (Actor, error) {
			return Actor{ID: principal.ID, Label: principal.ID}, nil
		},
	}
}

// User is a profile whose owning account controls access to the profile and its display name.
type User struct {
	_ struct{} `golem:"model;id=instanceextensions.User;table=users;graphql=User"`
	// ID identifies the profile and keys batched greetings.
	ID int64 `db:"id" golem:"pk"`
	// Owner identifies the account authorized to read or rename the profile.
	Owner string `db:"owner"`
	// Name is the profile display name, subject to the caller’s field permissions.
	Name string `db:"name"`
}

func (User) GolemModel() golem.ModelSpec[User] { return golem.DefineModel(golem.Subscriptions[User]()) }

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "instance_extensions")
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Providers(schema, golem.SQLite)
}

func (User) DefinePolicy(rules *golem.Rules[User], actor Actor) {
	owned := Users.Owner.Eq(actor.ID)
	rules.CanRead(owned)
	rules.CanReadFields(owned, Users.ID, Users.Owner)
	rules.CannotReadFields(owned, Users.Name)
	rules.CanReadFields(owned.And(Users.Name.EndsWith("-open")), Users.Name)
	golem.Within(rules, (*Handlers)(nil).Rename).CanUpdate(owned)
	golem.Within(rules, (*Handlers)(nil).Rename).CanUpdateFields(owned, Users.Name)
	golem.Within(rules, (*Handlers)(nil).RenameInTx).CanUpdate(owned)
	golem.Within(rules, (*Handlers)(nil).RenameInTx).CanUpdateFields(owned, Users.Name)
}

type NoArgs struct{}
type GreetingArgs struct {
	// Text supplies the caller’s message to include in the greeting.
	Text string `golem:"graphql=text"`
}
type RenameArgs struct {
	// ID identifies the profile to rename.
	ID int64 `golem:"graphql=id"`
	// Name supplies the replacement display name before the application prefix is added.
	Name string `golem:"graphql=name"`
}

func DefineGraphQL(schema *golem.GraphQLSchema) {
	golem.ExtensionReceiver[*Handlers](schema)
	golem.Query(schema, "greeting", (*Handlers)(nil).Greeting)
	golem.Mutation(schema, "rename", (*Handlers)(nil).Rename)
}

func DefineOperations(operations *golem.Operations) {
	golem.TxOperation(operations, "RenameInTx", (*Handlers)(nil).RenameInTx)
}

func (User) DefineGraphQL(schema *golem.GraphQLModel[User]) {
	golem.ComputedField(schema, "scopedGreeting", golem.GraphQLString().NonNull(), (*Handlers)(nil).ScopedGreeting, golem.Requires(Users.ID, Users.Name))
	golem.BatchedComputedField(schema, "scopedBatchGreeting", golem.GraphQLString().NonNull(), Users.ID, (*Handlers)(nil).ScopedBatchGreeting, 2, golem.Requires(Users.ID, Users.Name))
}

type Handlers struct {
	Prefix   string
	mu       sync.Mutex
	scopes   []*ReadScope[Principal]
	batches  []int
	withheld bool
}

// Greeting combines the application’s prefix, the caller’s identity, and the supplied message.
func (handlers *Handlers) Greeting(ctx context.Context, _ *Caller[Principal], args GreetingArgs) (string, error) {
	return handlers.Prefix + ":" + golem.ActorFrom[Actor](ctx).ID + ":" + args.Text, nil
}

// Rename stores the application-prefixed display name for the selected profile and returns the prefix.
func (handlers *Handlers) Rename(ctx context.Context, caller *Caller[Principal], args RenameArgs) (string, error) {
	_, err := caller.Users.Update(ctx, Users.ByID.Value(args.ID), Users.Update(Users.Name.Set(handlers.Prefix+":"+args.Name)))
	return handlers.Prefix, err
}

func (handlers *Handlers) RenameInTx(ctx context.Context, tx *CallerTx[Principal], args RenameArgs) (string, error) {
	_, err := tx.Users.Update(ctx, Users.ByID.Value(args.ID), Users.Update(Users.Name.Set(handlers.Prefix+":"+args.Name)))
	return handlers.Prefix, err
}

// ScopedGreeting combines the profile name, caller label, and count of profiles returned by a bounded read.
func (handlers *Handlers) ScopedGreeting(ctx context.Context, scope *ReadScope[Principal], parent golem.Row[User], _ NoArgs) (string, error) {
	rows, err := scope.Users.FindMany(ctx, Users.Take(10), Users.Select(Users.ID))
	if err != nil {
		return "", err
	}
	handlers.recordScope(scope, []golem.Row[User]{parent}, false)
	return handlers.parentGreeting(ctx, parent, len(rows)), nil
}

// ScopedBatchGreeting computes a scoped greeting for each profile in a batch.
func (handlers *Handlers) ScopedBatchGreeting(ctx context.Context, scope *ReadScope[Principal], parents []golem.Row[User], _ NoArgs) (map[int64]string, error) {
	rows, err := scope.Users.FindMany(ctx, Users.Take(10), Users.Select(Users.ID))
	if err != nil {
		return nil, err
	}
	handlers.recordScope(scope, parents, true)
	result := make(map[int64]string, len(parents))
	for _, parent := range parents {
		id, present := golem.Value(parent, Users.ID).Get()
		if !present {
			return nil, fmt.Errorf("authorized parent key is absent")
		}
		result[id] = handlers.parentGreeting(ctx, parent, len(rows))
	}
	return result, nil
}

func (handlers *Handlers) parentGreeting(ctx context.Context, parent golem.Row[User], count int) string {
	name, present := golem.Value(parent, Users.Name).Get()
	if !present {
		name = "masked"
	}
	return fmt.Sprintf("%s:%s:%s:%d", handlers.Prefix, golem.ActorFrom[Actor](ctx).Label, name, count)
}

func (handlers *Handlers) recordScope(scope *ReadScope[Principal], parents []golem.Row[User], batch bool) {
	handlers.mu.Lock()
	defer handlers.mu.Unlock()
	handlers.scopes = append(handlers.scopes, scope)
	if batch {
		handlers.batches = append(handlers.batches, len(parents))
	}
	for _, parent := range parents {
		if golem.Value(parent, Users.Owner).State() == golem.ReadUnselected {
			handlers.withheld = true
		}
	}
}

func (handlers *Handlers) ReadEvidence() (scopes []*ReadScope[Principal], batches []int, withheld bool) {
	handlers.mu.Lock()
	defer handlers.mu.Unlock()
	return append([]*ReadScope[Principal](nil), handlers.scopes...), append([]int(nil), handlers.batches...), handlers.withheld
}

type HookCountKey struct{}

func (User) AfterFindMany(ctx context.Context, _ UserFindManyResult) error {
	if count, ok := ctx.Value(HookCountKey{}).(*atomic.Int64); ok {
		count.Add(1)
	}
	return nil
}
