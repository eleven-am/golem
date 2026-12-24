package nestedwritesprecedence

import "github.com/eleven-am/golem/go/golem"

type Shelf struct {
	_ struct{} `golem:"model;table=shelves;graphql=Shelf"`

	ID     golem.UUID `db:"id" golem:"pk;default=uuid"`
	Name   string     `db:"name"`
	Books  []Book     `db:"-" golem:"relation=has_many;fields=id;references=shelf_id"`
	Labels []Label    `db:"-" golem:"relation=has_many;fields=id;references=shelf_id;nested=none"`
}

func (Shelf) GolemModel() golem.ModelSpec[Shelf] {
	return golem.DefineModel(golem.GraphQL[Shelf](golem.GraphQLNestedWrites(golem.NestedWrite)))
}

type Book struct {
	_ struct{} `golem:"model;table=books;graphql=Book"`

	ID      golem.UUID `db:"id" golem:"pk;default=uuid"`
	Title   string     `db:"title"`
	ShelfID golem.UUID `db:"shelf_id"`
	Shelf   *Shelf     `db:"-" golem:"relation=belongs_to;fields=shelf_id;references=id"`
}

type Label struct {
	_ struct{} `golem:"model;table=labels;graphql=Label"`

	ID      golem.UUID `db:"id" golem:"pk;default=uuid"`
	Text    string     `db:"text"`
	ShelfID golem.UUID `db:"shelf_id"`
	Shelf   *Shelf     `db:"-" golem:"relation=belongs_to;fields=shelf_id;references=id;nested=connect"`
}
