package nestedwritestagged

import "github.com/eleven-am/golem/go/golem"

type User struct {
	_ struct{} `golem:"model;table=users;graphql=User"`

	ID          golem.UUID   `db:"id" golem:"pk;default=uuid"`
	Email       string       `db:"email" golem:"system"`
	DisplayName string       `db:"display_name" golem:"system"`
	Collections []Collection `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
	Tags        []Tag        `db:"-" golem:"relation=has_many;fields=id;references=user_id;nested=none"`
	Bookmarks   []Bookmark   `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
	Highlights  []Highlight  `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
}

func (User) GolemModel() golem.ModelSpec[User] {
	return golem.DefineModel(golem.GraphQL[User](golem.GraphQLOperations(golem.GraphQLFindOne)))
}

func (User) DefinePolicy(rules *golem.Rules[User], actor Actor) {
	rules.CanRead(Users.ID.Eq(actor.UserID))
}

type Collection struct {
	_ struct{} `golem:"model;table=collections;graphql=Collection"`

	ID        golem.UUID `db:"id" golem:"pk;default=uuid"`
	Name      string     `db:"name"`
	UserID    golem.UUID `db:"user_id" golem:"immutable"`
	User      *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id;immutable"`
	Bookmarks []Bookmark `db:"-" golem:"relation=has_many;fields=id;references=collection_id;readonly"`
}

func (Collection) GolemModel() golem.ModelSpec[Collection] {
	return golem.DefineModel(golem.GraphQL[Collection](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLFindMany, golem.GraphQLCreate, golem.GraphQLUpdate, golem.GraphQLDelete)))
}

func (Collection) DefinePolicy(rules *golem.Rules[Collection], actor Actor) {
	own := Collections.UserID.Eq(actor.UserID)
	rules.CanRead(own)
	rules.CanCreate(own)
	rules.CanUpdate(own)
	rules.CanDelete(own)
}

type Tag struct {
	_ struct{} `golem:"model;table=tags;graphql=Tag"`

	ID         golem.UUID  `db:"id" golem:"pk;default=uuid"`
	Name       string      `db:"name"`
	UserID     golem.UUID  `db:"user_id" golem:"immutable"`
	User       *User       `db:"-" golem:"relation=belongs_to;fields=user_id;references=id;immutable"`
	Highlights []Highlight `db:"-" golem:"relation=has_many;fields=id;references=tag_id;readonly"`
}

func (Tag) GolemModel() golem.ModelSpec[Tag] {
	return golem.DefineModel(golem.GraphQL[Tag](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLFindMany, golem.GraphQLCreate, golem.GraphQLUpdate, golem.GraphQLDelete)))
}

func (Tag) DefinePolicy(rules *golem.Rules[Tag], actor Actor) {
	own := Tags.UserID.Eq(actor.UserID)
	rules.CanRead(own)
	rules.CanCreate(own)
	rules.CanUpdate(own)
	rules.CanDelete(own)
}

type Bookmark struct {
	_ struct{} `golem:"model;table=bookmarks;graphql=Bookmark"`

	ID           golem.UUID  `db:"id" golem:"pk;default=uuid"`
	URL          string      `db:"url"`
	UserID       golem.UUID  `db:"user_id"`
	CollectionID golem.UUID  `db:"collection_id"`
	User         *User       `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
	Collection   *Collection `db:"-" golem:"relation=belongs_to;fields=collection_id;references=id"`
	Highlights   []Highlight `db:"-" golem:"relation=has_many;fields=id;references=bookmark_id"`
}

func (Bookmark) DefinePolicy(rules *golem.Rules[Bookmark], actor Actor) {
	rules.CanRead(Bookmarks.UserID.Eq(actor.UserID))
}

type Highlight struct {
	_ struct{} `golem:"model;table=highlights;graphql=Highlight"`

	ID         golem.UUID `db:"id" golem:"pk;default=uuid"`
	Text       string     `db:"text"`
	UserID     golem.UUID `db:"user_id"`
	BookmarkID golem.UUID `db:"bookmark_id"`
	TagID      golem.UUID `db:"tag_id"`
	User       *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
	Bookmark   *Bookmark  `db:"-" golem:"relation=belongs_to;fields=bookmark_id;references=id"`
	Tag        *Tag       `db:"-" golem:"relation=belongs_to;fields=tag_id;references=id"`
}

func (Highlight) DefinePolicy(rules *golem.Rules[Highlight], actor Actor) {
	rules.CanRead(Highlights.UserID.Eq(actor.UserID))
}
