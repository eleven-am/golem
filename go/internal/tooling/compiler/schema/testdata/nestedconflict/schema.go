package nestedconflict

import declaration "github.com/eleven-am/golem/go/golem"

func DefineSchema(schema *declaration.Schema) {
	declaration.SchemaName(schema, "nestedconflict")
	declaration.Actor[Actor](schema)
	declaration.Model[Article](schema)
	declaration.NestedWrites(schema, "write")
	declaration.NestedWrites(schema, declaration.NestedWrite)
	declaration.NestedWrites(schema, declaration.NestedConnect)
}

type Actor struct {
	ID declaration.UUID
}
