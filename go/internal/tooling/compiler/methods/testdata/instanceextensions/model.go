package instanceextensions

import (
	"context"

	g "github.com/eleven-am/golem/go/golem"
)

type Principal struct{ ID string }
type Caller[P any] struct{}
type CallerTx[P any] struct{}
type ReadScope[P any] struct{}

type User struct {
	ID   int64
	Name string
}

type GreetingArgs struct {
	Prefix string `golem:"graphql=prefix"`
}

type Handlers struct {
	Prefix string
}

func DefineGraphQL(graphql *g.GraphQLSchema) {
	g.ExtensionReceiver[*Handlers](graphql)
	g.Query(graphql, "greeting", (*Handlers)(nil).Greeting)
	g.Mutation(graphql, "renameUser", (*Handlers)(nil).RenameUser)
}

func DefineOperations(operations *g.Operations) {
	g.TxOperation(operations, "Rename", (*Handlers)(nil).Rename)
}

func (User) DefineGraphQL(graphql *g.GraphQLModel[User]) {
	g.ComputedField(graphql, "scopedGreeting", g.GraphQLString(), (*Handlers)(nil).ScopedGreeting, g.Requires(Users.Name))
	g.BatchedComputedField(graphql, "scopedBatchGreeting", g.GraphQLString(), Users.ID, (*Handlers)(nil).ScopedBatchGreeting, 2, g.Requires(Users.ID, Users.Name))
}

func (handler *Handlers) ScopedGreeting(_ context.Context, _ *ReadScope[Principal], _ g.Row[User], args GreetingArgs) (string, error) {
	return handler.Prefix + args.Prefix, nil
}

func (handler *Handlers) ScopedBatchGreeting(_ context.Context, _ *ReadScope[Principal], parents []g.Row[User], args GreetingArgs) (map[int64]string, error) {
	result := make(map[int64]string, len(parents))
	for _, parent := range parents {
		if id, present := g.Value(parent, Users.ID).Get(); present {
			result[id] = handler.Prefix + args.Prefix
		}
	}
	return result, nil
}

func (handler *Handlers) Rename(_ context.Context, _ *CallerTx[Principal], args GreetingArgs) (string, error) {
	return handler.Prefix + args.Prefix, nil
}

func (handler *Handlers) Greeting(_ context.Context, _ *Caller[Principal], args GreetingArgs) (string, error) {
	return handler.Prefix + args.Prefix, nil
}

func (handler *Handlers) RenameUser(_ context.Context, _ *Caller[Principal], args GreetingArgs) (string, error) {
	return handler.Prefix + args.Prefix, nil
}
