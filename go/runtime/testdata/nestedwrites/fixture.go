package nestedwrites

import golem "github.com/eleven-am/golem/go/golem"

type Principal struct {
	UserID golem.UUID
}

type Actor struct {
	UserID golem.UUID
}

// User owns the records targeted by nested mutations.
type User struct {
	_ struct{} `golem:"model;id=nestedwrites.User;table=users;graphql=User"`

	// ID identifies the user and is matched against the caller for self-service updates.
	ID golem.UUID `db:"id" golem:"id=nestedwrites.User.ID;pk"`
	// Name is the display label stored on the user record.
	Name string `db:"name" golem:"type=varchar(80)"`
	// Attachments are the records linked to the user for nested attachment writes.
	Attachments []Attachment `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
	// Notes are linked to the user through the connect-only nested relation.
	Notes []Note `db:"-" golem:"relation=has_many;fields=id;references=user_id;nested=connect"`
	// Folders are the records currently linked to this user.
	Folders []Folder `db:"-" golem:"relation=has_many;fields=id;references=user_id"`
}

// Attachment is a named record owned by a user and available for nested writes.
type Attachment struct {
	_ struct{} `golem:"model;id=nestedwrites.Attachment;table=attachments;graphql=Attachment"`

	// ID uniquely identifies the attachment in selectors.
	ID golem.UUID `db:"id" golem:"id=nestedwrites.Attachment.ID;pk"`
	// UserID identifies the owning user checked by the attachment policy.
	UserID golem.UUID `db:"user_id"`
	// Name stores the attachment label.
	Name string `db:"name" golem:"type=varchar(80)"`
	// Verified records the attachment verification flag.
	Verified bool `db:"verified"`
	// User is the owner linked by the attachment user identifier.
	User *User `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
}

// Note stores text owned by a user and can be linked through the nested notes relation.
type Note struct {
	_ struct{} `golem:"model;id=nestedwrites.Note;table=notes;graphql=Note"`

	// ID uniquely identifies this note in connection selectors.
	ID golem.UUID `db:"id" golem:"id=nestedwrites.Note.ID;pk"`
	// UserID identifies the owning user checked by the note policy.
	UserID golem.UUID `db:"user_id"`
	// Body stores the text of the note.
	Body string `db:"body" golem:"type=varchar(80)"`
	// User is the owning record referenced by the note.
	User *User `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
}

// Folder is a named record linked to a user.
type Folder struct {
	_ struct{} `golem:"model;id=nestedwrites.Folder;table=folders;graphql=Folder"`

	// ID uniquely identifies the folder.
	ID golem.UUID `db:"id" golem:"id=nestedwrites.Folder.ID;pk"`
	// UserID identifies the user to whom the folder belongs.
	UserID golem.UUID `db:"user_id"`
	// Name stores the folder label.
	Name string `db:"name" golem:"type=varchar(80)"`
	// User is the record referenced by the folder user identifier.
	User *User `db:"-" golem:"relation=belongs_to;fields=user_id;references=id"`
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
