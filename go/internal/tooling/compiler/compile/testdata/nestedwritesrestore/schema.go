package nestedwritesrestore

import "github.com/eleven-am/golem/go/golem"

type Actor struct {
	UserID golem.UUID
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nestedwritesrestore")
	golem.NestedWrites(schema, golem.NestedWrite)
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Model[Collection](schema)
	golem.Model[Tag](schema)
	golem.Model[Bookmark](schema)
	golem.Model[Highlight](schema)
	golem.Providers(schema, golem.SQLite)
}
