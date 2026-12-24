package pkimmutable

import "github.com/eleven-am/golem/go/golem"

type Token struct {
	_ struct{} `golem:"model;table=tokens;graphql=Token"`

	Code  string `db:"code" golem:"pk;immutable"`
	Label string `db:"label"`
}

type Badge struct {
	_ struct{} `golem:"model;table=badges;graphql=Badge"`

	Code  string `db:"code" golem:"pk"`
	Label string `db:"label"`
}

type Actor struct{}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "pkimmutable")
	golem.Actor[Actor](schema)
	golem.Model[Token](schema)
	golem.Model[Badge](schema)
	golem.Providers(schema, golem.SQLite)
}
