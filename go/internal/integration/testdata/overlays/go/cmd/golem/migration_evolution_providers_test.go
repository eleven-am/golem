package main

import (
	"strings"
	"testing"
)

func TestMigrationRenamesAReferencedTableOnEveryProvider(t *testing.T) {
	t.Parallel()
	value := newEvolution(t, defaultEvolutionSchema())
	renamed := value.schema
	renamed.authorsTable = "writers"
	value.write(renamed)
	value.mustMigrate("rename_authors")
	value.assertRowsKept("writers", "id")
	value.exec(`INSERT INTO "notes" ("id","author_id","title","body") VALUES ('00000000-0000-4000-8000-000000000003','` + evolutionAuthorID + `','second','kept')`)
}

func TestMigrationRenamesAReferencedKeyColumnOnEveryProvider(t *testing.T) {
	t.Parallel()
	value := newEvolution(t, defaultEvolutionSchema())
	renamed := value.schema
	renamed.authorIDColumn = "author_key"
	value.write(renamed)
	value.mustMigrate("rename_author_key")
	value.assertRowsKept("authors", "author_key")
	value.exec(`INSERT INTO "notes" ("id","author_id","title","body") VALUES ('00000000-0000-4000-8000-000000000003','` + evolutionAuthorID + `','second','kept')`)
}

func TestMigrationReordersFieldsOnEveryProvider(t *testing.T) {
	t.Parallel()
	value := newEvolution(t, defaultEvolutionSchema())
	reordered := value.schema
	reordered.noteFields = []string{"ID", "AuthorID", "Body", "Title", "Author"}
	value.write(reordered)
	value.mustMigrate("reorder_note_fields")
	value.assertRowsKept("authors", "id")
	value.exec(`INSERT INTO "notes" ("id","author_id","title","body") VALUES ('00000000-0000-4000-8000-000000000003','` + evolutionAuthorID + `','second','kept')`)
}

func TestMigrationInsertsAFieldBeforeExistingFieldsOnEveryProvider(t *testing.T) {
	t.Parallel()
	value := newEvolution(t, defaultEvolutionSchema())
	inserted := value.schema
	inserted.noteFields = []string{"ID", "AuthorID", "Summary", "Title", "Body", "Author"}
	value.write(inserted)
	value.mustMigrate("add_note_summary")
	value.assertRowsKept("authors", "id")
	value.exec(`INSERT INTO "notes" ("id","author_id","summary","title","body") VALUES ('00000000-0000-4000-8000-000000000003','` + evolutionAuthorID + `','short','second','kept')`)
}

func TestMigrationChangesAStringLengthOnEveryProvider(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"varchar(500)", "unbounded"} {
		t.Run("to "+target, func(t *testing.T) {
			t.Parallel()
			value := newEvolution(t, defaultEvolutionSchema())
			widened := value.schema
			widened.titleType = strings.TrimPrefix(target, "unbounded")
			value.write(widened)
			value.mustMigrate("widen_note_title")
			value.assertRowsKept("authors", "id")
			value.exec(`INSERT INTO "notes" ("id","author_id","title","body") VALUES ('00000000-0000-4000-8000-000000000003','` + evolutionAuthorID + `','` + strings.Repeat("x", 300) + `','kept')`)
		})
	}
}
