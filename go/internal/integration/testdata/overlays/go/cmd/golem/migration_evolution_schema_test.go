package main

import (
	"strings"
)

const evolutionAuthorID = "00000000-0000-4000-8000-000000000001"
const evolutionNoteID = "00000000-0000-4000-8000-000000000002"

type evolutionSchema struct {
	authorsTable   string
	authorIDColumn string
	handleType     string
	titleType      string
	titleOptional  bool
	bodyColumn     string
	titleColumn    string
	noteFields     []string
	providers      string
}

func defaultEvolutionSchema() evolutionSchema {
	return evolutionSchema{
		authorsTable:   "authors",
		authorIDColumn: "id",
		handleType:     "varchar(40)",
		titleType:      "varchar(200)",
		bodyColumn:     "body",
		titleColumn:    "title",
		noteFields:     []string{"ID", "AuthorID", "Title", "Body", "Author"},
		providers:      "golem.SQLite, golem.PostgreSQL",
	}
}

func (schema evolutionSchema) source() string {
	titleGoType := "string"
	titleType := ""
	if schema.titleType != "" {
		titleType = ";type=" + schema.titleType
	}
	if schema.titleOptional {
		titleGoType = "*string"
	}
	noteFields := map[string]string{
		"ID":           "ID golem.UUID `db:\"id\" golem:\"id=evolution.Note.ID;pk;default=uuid\"`",
		"AuthorID":     "AuthorID golem.UUID `db:\"author_id\" golem:\"id=evolution.Note.AuthorID\"`",
		"Title":        "Title " + titleGoType + " `db:\"" + schema.titleColumn + "\" golem:\"id=evolution.Note.Title" + titleType + "\"`",
		"Body":         "Body string `db:\"" + schema.bodyColumn + "\" golem:\"id=evolution.Note.Body\"`",
		"Slug":         "Slug string `db:\"slug\" golem:\"id=evolution.Note.Slug\"`",
		"Rating":       "Rating int32 `db:\"rating\" golem:\"id=evolution.Note.Rating\"`",
		"Summary":      "Summary *string `db:\"summary\" golem:\"id=evolution.Note.Summary\"`",
		"AnchorOn":     "AnchorOn golem.Date `db:\"anchor_on\" golem:\"id=evolution.Note.AnchorOn\"`",
		"AnchorAmount": "AnchorAmount golem.Decimal `db:\"anchor_amount\" golem:\"id=evolution.Note.AnchorAmount;type=decimal(12,2)\"`",
		"Author":       "Author *Author `db:\"-\" golem:\"relation=belongs_to;fields=author_id;references=" + schema.authorIDColumn + "\"`",
	}
	var fields []string
	for _, name := range schema.noteFields {
		fields = append(fields, "\t"+noteFields[name])
	}
	return `package evolution

import "github.com/eleven-am/golem/go/golem"

type Actor struct{ ID int64 }

type Author struct {
	_ struct{} ` + "`golem:\"model;id=evolution.Author;table=" + schema.authorsTable + "\"`" + `
	ID     golem.UUID ` + "`db:\"" + schema.authorIDColumn + "\" golem:\"id=evolution.Author.ID;pk;default=uuid\"`" + `
	Handle string     ` + "`db:\"handle\" golem:\"id=evolution.Author.Handle;type=" + schema.handleType + "\"`" + `
	Notes  []Note     ` + "`db:\"-\" golem:\"relation=has_many;fields=" + schema.authorIDColumn + ";references=author_id\"`" + `
}

type Note struct {
	_ struct{} ` + "`golem:\"model;id=evolution.Note;table=notes\"`" + `
` + strings.Join(fields, "\n") + `
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "evolution")
	golem.Actor[Actor](schema)
	golem.Model[Author](schema)
	golem.Model[Note](schema)
	golem.Providers(schema, ` + schema.providers + `)
}

func (Author) DefinePolicy(rules *golem.Rules[Author], actor Actor) {
	_ = rules
	_ = actor
}

func (Note) DefinePolicy(rules *golem.Rules[Note], actor Actor) {
	_ = rules
	_ = actor
}
`
}
