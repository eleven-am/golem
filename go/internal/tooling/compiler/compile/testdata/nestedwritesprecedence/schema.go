package nestedwritesprecedence

import "github.com/eleven-am/golem/go/golem"

type Actor struct{}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nestedwritesprecedence")
	golem.Actor[Actor](schema)
	golem.NestedWrites(schema, golem.NestedNone)
	golem.Model[Shelf](schema)
	golem.Model[Book](schema)
	golem.Model[Label](schema)
	golem.Providers(schema, golem.SQLite)
}
