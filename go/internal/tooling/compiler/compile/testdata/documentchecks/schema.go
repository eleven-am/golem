package documentchecks

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{}
type Principal string
type Entry struct {
	_     struct{}   `golem:"model;table=entries"`
	ID    golem.UUID `db:"id" golem:"pk"`
	Title string     `db:"title"`
}
type Args struct{}

func DefineSchema(schema *golem.Schema) {
	golem.WithDataIncarnation(schema)
	golem.SchemaName(schema, "document_checks")
	golem.Actor[Actor](schema)
	golem.Model[Entry](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Entry) GolemModel() golem.ModelSpec[Entry] {
	return golem.DefineModel(golem.Subscriptions[Entry]())
}

func (Entry) DefinePolicy(rules *golem.Rules[Entry], _ Actor) {
	rules.CanRead(golem.All[Entry]())
}

func (Entry) DefineGraphQL(schema *golem.GraphQLModel[Entry]) {
	golem.ComputedField(schema, "related", golem.GraphQLList(golem.GraphQLObject[Entry]().NonNull(), 100).NonNull(), Entry{}.Related)
}

func (Entry) Related(context.Context, golem.Row[Entry], Args) ([]golem.Row[Entry], error) {
	panic("document checks must not execute a computed resolver")
}

func DefineGraphQL(schema *golem.GraphQLSchema) {
	golem.PageQuery(schema, "feed", Feed, golem.PageLimits(25, 50, 50), golem.PageRevision("cost-fixture"))
}

func Feed(context.Context, *Caller[Principal], golem.PageRequest[Args]) (golem.PageBatch[golem.Row[Entry]], error) {
	panic("document checks must not execute a page resolver")
}
