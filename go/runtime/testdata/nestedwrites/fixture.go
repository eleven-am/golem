package nestedwrites

import golem "github.com/eleven-am/golem/go/golem"

type Principal struct {
	UserID golem.UUID
}

type Actor struct {
	UserID golem.UUID
}

type User struct {
	_ struct{} `golem:"model;id=nestedwrites.User;table=users;graphql=User"`

	ID          golem.UUID   `db:"id" golem:"id=nestedwrites.User.ID;pk"`
	Name        string       `db:"name" golem:"type=varchar(80)"`
	Attachments []Attachment `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
	Notes       []Note       `db:"-" golem:"relation=has_many;fields=id;references=user_id;nested=connect"`
	Folders     []Folder     `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
}

type Attachment struct {
	_ struct{} `golem:"model;id=nestedwrites.Attachment;table=attachments;graphql=Attachment"`

	ID       golem.UUID `db:"id" golem:"id=nestedwrites.Attachment.ID;pk"`
	UserID   golem.UUID `db:"user_id"`
	Name     string     `db:"name" golem:"type=varchar(80)"`
	Verified bool       `db:"verified"`
	User     *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
}

type Note struct {
	_ struct{} `golem:"model;id=nestedwrites.Note;table=notes;graphql=Note"`

	ID     golem.UUID `db:"id" golem:"id=nestedwrites.Note.ID;pk"`
	UserID golem.UUID `db:"user_id"`
	Body   string     `db:"body" golem:"type=varchar(80)"`
	User   *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
}

type Folder struct {
	_ struct{} `golem:"model;id=nestedwrites.Folder;table=folders;graphql=Folder"`

	ID     golem.UUID `db:"id" golem:"id=nestedwrites.Folder.ID;pk"`
	UserID golem.UUID `db:"user_id"`
	Name   string     `db:"name" golem:"type=varchar(80)"`
	User   *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
}

func (User) GolemModel() golem.ModelSpec[User] {
	return golem.DefineModel(
		golem.GraphQL[User](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLUpdate)),
	)
}

func (Attachment) GolemModel() golem.ModelSpec[Attachment] {
	return golem.DefineModel(
		golem.GraphQL[Attachment](golem.GraphQLOperations(golem.GraphQLFindOne)),
	)
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(
		golem.GraphQL[Note](golem.GraphQLOperations(golem.GraphQLFindOne)),
	)
}

func (Folder) GolemModel() golem.ModelSpec[Folder] {
	return golem.DefineModel(
		golem.GraphQL[Folder](golem.GraphQLOperations(golem.GraphQLFindOne)),
	)
}

func (Folder) DefinePolicy(rules *golem.Rules[Folder], _ Actor) {
	rules.CanRead(golem.All[Folder]())
	rules.CanUpdate(golem.All[Folder]())
}

func (User) DefinePolicy(rules *golem.Rules[User], actor Actor) {
	self := Users.ID.Eq(actor.UserID)
	rules.CanRead(self)
	rules.CanUpdate(self)
}

func (Attachment) DefinePolicy(rules *golem.Rules[Attachment], actor Actor) {
	own := Attachments.UserID.Eq(actor.UserID)
	rules.CanRead(own)
	rules.CanCreate(own)
	rules.CanUpdate(own)
	rules.CanDelete(own)
}

func (Note) DefinePolicy(rules *golem.Rules[Note], actor Actor) {
	own := Notes.UserID.Eq(actor.UserID)
	rules.CanRead(own)
	rules.CanCreate(own)
	rules.CanUpdate(own)
	rules.CanDelete(own)
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nested_writes")
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Model[Attachment](schema)
	golem.Model[Note](schema)
	golem.Model[Folder](schema)
	golem.Providers(schema, golem.SQLite)
}
