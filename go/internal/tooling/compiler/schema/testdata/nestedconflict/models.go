package nestedconflict

import declaration "github.com/eleven-am/golem/go/golem"

type Article struct {
	_ struct{} `golem:"model;table=articles"`

	ID       declaration.UUID `db:"id" golem:"pk;default=uuid"`
	Title    string           `db:"title" golem:"nested=write"`
	AuthorID declaration.UUID `db:"author_id"`
	Author   *Article         `db:"-" golem:"relation=belongs_to;fields=author_id;references=id;nested=everything"`
	EditorID declaration.UUID `db:"editor_id"`
	Editor   *Article         `db:"-" golem:"relation=belongs_to;fields=editor_id;references=id;hidden;nested=connect"`
	ParentID declaration.UUID `db:"parent_id"`
	Parent   *Article         `db:"-" golem:"relation=belongs_to;fields=parent_id;references=id;readonly;nested=write"`
}
