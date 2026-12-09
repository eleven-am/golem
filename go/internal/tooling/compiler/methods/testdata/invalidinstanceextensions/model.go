package invalidinstanceextensions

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
type Other struct{ ID int64 }
type Args struct{}
type Handlers struct{}

func DefineGraphQL(schema *g.GraphQLSchema) {
	g.ExtensionReceiver[Handlers](schema)
	g.Query(schema, "unregistered", (*Handlers)(nil).Query)
}

func DefineOperations(operations *g.Operations) {
	g.TxOperation(operations, "Unregistered", (*Handlers)(nil).Run)
}

func (User) DefineGraphQL(schema *g.GraphQLModel[User]) {
	g.ComputedField(schema, "fullCaller", g.GraphQLString(), User{}.FullCaller)
	g.BatchedComputedField(schema, "wrongParent", g.GraphQLString(), Users.ID, WrongParent, 2)
	g.BatchedComputedField(schema, "wrongKey", g.GraphQLString(), Users.ID, WrongKey, 2)
}

func (*Handlers) Query(context.Context, *Caller[Principal], Args) (string, error) { return "", nil }
func (*Handlers) Run(context.Context, *CallerTx[Principal], Args) (string, error) { return "", nil }
func (User) FullCaller(context.Context, *Caller[Principal], g.Row[User], Args) (string, error) {
	return "", nil
}
func WrongParent(context.Context, *ReadScope[Principal], []g.Row[Other], Args) (map[int64]string, error) {
	return nil, nil
}
func WrongKey(context.Context, *ReadScope[Principal], []g.Row[User], Args) (map[int32]string, error) {
	return nil, nil
}
