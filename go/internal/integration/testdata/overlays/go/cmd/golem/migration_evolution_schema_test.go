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
		"ID":           "// ID identifies the note.\n\tID golem.UUID `db:\"id\" golem:\"id=evolution.Note.ID;pk;default=uuid\"`",
		"AuthorID":     "// AuthorID identifies the note’s author.\n\tAuthorID golem.UUID `db:\"author_id\" golem:\"id=evolution.Note.AuthorID\"`",
		"Title":        "// Title is the heading shown on the note.\n\tTitle " + titleGoType + " `db:\"" + schema.titleColumn + "\" golem:\"id=evolution.Note.Title" + titleType + "\"`",
		"Body":         "// Body contains the note text.\n\tBody string `db:\"" + schema.bodyColumn + "\" golem:\"id=evolution.Note.Body\"`",
		"Slug":         "// Slug is the URL segment for the note.\n\tSlug string `db:\"slug\" golem:\"id=evolution.Note.Slug\"`",
		"Rating":       "// Rating stores the rating assigned to the note.\n\tRating int32 `db:\"rating\" golem:\"id=evolution.Note.Rating\"`",
		"Summary":      "// Summary is a short description of the note.\n\tSummary *string `db:\"summary\" golem:\"id=evolution.Note.Summary\"`",
		"AnchorOn":     "// AnchorOn records the date associated with the note.\n\tAnchorOn golem.Date `db:\"anchor_on\" golem:\"id=evolution.Note.AnchorOn\"`",
		"AnchorAmount": "// AnchorAmount stores the exact decimal amount associated with the note.\n\tAnchorAmount golem.Decimal `db:\"anchor_amount\" golem:\"id=evolution.Note.AnchorAmount;type=decimal(12,2)\"`",
		"Author":       "// Author is the person who wrote the note.\n\tAuthor *Author `db:\"-\" golem:\"relation=belongs_to;fields=author_id;references=" + schema.authorIDColumn + "\"`",
	}
	var fields []string
	for _, name := range schema.noteFields {
		fields = append(fields, "\t"+noteFields[name])
	}
	return `package evolution

import "github.com/eleven-am/golem/go/golem"

type Actor struct{ ID int64 }

// Author owns the notes in the migration fixture.
type Author struct {
	_ struct{} ` + "`golem:\"model;id=evolution.Author;table=" + schema.authorsTable + "\"`" + `
	// ID identifies the author.
	ID     golem.UUID ` + "`db:\"" + schema.authorIDColumn + "\" golem:\"id=evolution.Author.ID;pk;default=uuid\"`" + `
	// Handle is the author’s unique public name.
	Handle string     ` + "`db:\"handle\" golem:\"id=evolution.Author.Handle;type=" + schema.handleType + "\"`" + `
	// Notes are the notes written by the author.
	Notes  []Note     ` + "`db:\"-\" golem:\"relation=has_many;fields=" + schema.authorIDColumn + ";references=author_id\"`" + `
}

// Note is an authored entry in the migration fixture.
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
