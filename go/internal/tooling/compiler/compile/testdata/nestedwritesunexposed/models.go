package nestedwritesunexposed

import "github.com/eleven-am/golem/go/golem"

type Note struct {
	_ struct{} `golem:"model;table=notes;graphql=Note"`

	ID       golem.UUID `db:"id" golem:"pk;default=uuid"`
	SecretID golem.UUID `db:"secret_id"`
	Secret   *Secret    `db:"-" golem:"relation=belongs_to;fields=secret_id;references=id;internal;nested=write"`
}

type Secret struct {
	_ struct{} `golem:"model;table=secrets;graphql=Secret"`

	ID    golem.UUID `db:"id" golem:"pk;default=uuid"`
	Value string     `db:"value"`
}

func (Secret) GolemModel() golem.ModelSpec[Secret] {
	return golem.DefineModel(golem.GraphQL[Secret](golem.GraphQLHidden()))
}
