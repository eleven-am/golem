package nestedwritesunexposed

import "github.com/eleven-am/golem/go/golem"

type Actor struct{}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nestedwritesunexposed")
	golem.Actor[Actor](schema)
	golem.Model[Note](schema)
	golem.Model[Secret](schema)
	golem.Providers(schema, golem.SQLite)
}
