package nestedwritesconnectroot

import "github.com/eleven-am/golem/go/golem"

type User struct {
	_ struct{} `golem:"model;table=users;graphql=User"`

	ID    golem.UUID `db:"id" golem:"pk;default=uuid"`
	Notes []Note     `db:"-" golem:"relation=has_many;fields=id;references=user_id;nested=connect"`
}

func (User) GolemModel() golem.ModelSpec[User] {
	return golem.DefineModel(golem.GraphQL[User](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLUpdate)))
}

func (User) DefinePolicy(rules *golem.Rules[User], actor Actor) {
	self := Users.ID.Eq(actor.UserID)
	rules.CanRead(self)
	rules.CanUpdate(self)
}

type Note struct {
	_ struct{} `golem:"model;table=notes;graphql=Note"`

	ID     golem.UUID `db:"id" golem:"pk;default=uuid"`
	Body   string     `db:"body"`
	UserID golem.UUID `db:"user_id"`
	User   *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(golem.GraphQL[Note](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLCreate)))
}

func (Note) DefinePolicy(rules *golem.Rules[Note], actor Actor) {
	rules.CanRead(Notes.UserID.Eq(actor.UserID))
	rules.CanCreate(Notes.UserID.Eq(actor.UserID))
}
