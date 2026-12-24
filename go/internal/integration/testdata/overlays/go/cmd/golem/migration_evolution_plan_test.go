package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/migration/workflow"
)

func TestMigrationPlanDoesNotCallHarmlessChangesDataLoss(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name   string
		change func(*evolutionSchema)
	}{
		{name: "rename checked column", change: func(schema *evolutionSchema) { schema.titleColumn = "headline" }},
		{name: "rename unchecked column", change: func(schema *evolutionSchema) { schema.bodyColumn = "content" }},
		{name: "widen string", change: func(schema *evolutionSchema) { schema.titleType = "varchar(500)" }},
		{name: "make optional", change: func(schema *evolutionSchema) { schema.titleOptional = true }},
		{name: "rename table", change: func(schema *evolutionSchema) { schema.authorsTable = "writers" }},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			value := newEvolution(t, defaultEvolutionSchema())
			changed := value.schema
			testCase.change(&changed)
			value.write(changed)
			plan := value.plan()
			var reviewedTypeChanges []string
			for _, warning := range plan.Warnings {
				if warning == "DATA_LOSS" {
					t.Fatalf("plan warnings=%v", plan.Warnings)
				}
			}
			for _, provider := range plan.Providers {
				for _, phase := range provider.Phases {
					for _, operation := range phase.Operations {
						if operation.Risk == "dataLoss" {
							t.Fatalf("%s %s is labelled dataLoss", provider.Provider, operation.Kind)
						}
						if operation.Approval.Required && operation.Kind != "alterColumnType" {
							t.Fatalf("%s %s demands an approval", provider.Provider, operation.Kind)
						}
						if operation.Approval.Required {
							reviewedTypeChanges = append(reviewedTypeChanges, operation.ID)
						}
					}
				}
			}
			if code, stdout, stderr := value.newMigration("harmless", reviewedTypeChanges); code != 0 {
				t.Fatalf("migration new code=%d stdout=%s stderr=%s", code, stdout, stderr)
			}
			for _, provider := range value.providers() {
				if code, stdout, stderr := value.apply(provider); code != 0 {
					t.Fatalf("apply %s code=%d stdout=%s stderr=%s", provider, code, stdout, stderr)
				}
				value.assertSchemaCurrent(provider)
			}
			value.assertRowsKept(changed.authorsTable, changed.authorIDColumn)
		})
	}
}

func TestMigrationNewReportsEveryMissingApprovalAtOnce(t *testing.T) {
	t.Parallel()
	value := newEvolution(t, defaultEvolutionSchema())
	dropped := value.schema
	dropped.noteFields = []string{"ID", "AuthorID", "Author"}
	value.write(dropped)
	required := value.requiredApprovals()
	if len(required) < 2 {
		t.Fatalf("dropping two fields requires approvals %v", required)
	}
	code, stdout, stderr := value.newMigration("drop_note_text", nil)
	if code == 0 {
		t.Fatalf("migration new without approvals succeeded: %s", stdout)
	}
	for _, operation := range required {
		if !strings.Contains(stderr, "--approve "+operation) {
			t.Fatalf("missing approval %s is not reported:\n%s", operation, stderr)
		}
	}
}

func TestMigrationNewExplainsARequiredFieldWithoutADefault(t *testing.T) {
	t.Parallel()
	for _, providers := range []string{"golem.SQLite", "golem.SQLite, golem.PostgreSQL"} {
		t.Run(providers, func(t *testing.T) {
			t.Parallel()
			initial := defaultEvolutionSchema()
			initial.providers = providers
			value := newEvolution(t, initial)
			added := value.schema
			added.noteFields = []string{"ID", "AuthorID", "Title", "Body", "Slug", "Author"}
			value.write(added)
			before := treeSnapshot(t, filepath.Join(value.module, "migrations"))
			code, stdout, stderr := value.newMigration("add_note_slug", nil)
			if providers == "golem.SQLite" {
				if code != 0 || stderr != "" {
					t.Fatalf("pending draft code=%d stdout=%s stderr=%s", code, stdout, stderr)
				}
				var output migrationNewOutput
				if err := json.Unmarshal([]byte(stdout), &output); err != nil {
					t.Fatal(err)
				}
				draftPath := filepath.ToSlash(filepath.Join("migrations", workflow.PendingBackfillFilename))
				if output.FormatVersion != migrationOutputFormatVersion || !output.Pending || output.MigrationID != "0002_add_note_slug" || !reflect.DeepEqual(output.Providers, []ir.Provider{ir.SQLite}) || output.Draft != draftPath || !reflect.DeepEqual(output.Changed, []string{draftPath}) {
					t.Fatalf("pending draft output=%#v", output)
				}
				after := treeSnapshot(t, filepath.Join(value.module, "migrations"))
				draftBytes, present := after[workflow.PendingBackfillFilename]
				if !present {
					t.Fatal("pending draft was not written")
				}
				var draft workflow.PendingBackfill
				if err := json.Unmarshal([]byte(draftBytes), &draft); err != nil {
					t.Fatal(err)
				}
				if draft.FormatVersion != workflow.PendingBackfillFormatVersion || draft.Root != "migrations" || draft.MigrationID != output.MigrationID || draft.Provider != ir.SQLite || draft.Entry.ID != output.MigrationID || draft.Entry.AfterSnapshot.Provider.Provider != ir.SQLite {
					t.Fatalf("pending draft identity=%#v", draft)
				}
				delete(after, workflow.PendingBackfillFilename)
				// Includes the published head, manifests and every reviewed SQL
				// byte: only the draft may appear before reviewed attach.
				if !reflect.DeepEqual(before, after) {
					t.Fatal("pending backfill changed published migration history or added SQL")
				}
				if _, err := os.Stat(filepath.Join(value.module, "migrations", "sqlite", "0002_add_note_slug.sql")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("pending draft published SQL: %v", err)
				}
				return
			}
			if after := treeSnapshot(t, filepath.Join(value.module, "migrations")); !reflect.DeepEqual(before, after) {
				t.Fatal("unsupported multi-provider backfill changed migration history")
			}
			if code == 0 {
				t.Fatalf("migration new succeeded: %s", stdout)
			}
			if strings.Contains(stderr, "exactly one PostgreSQL provider") || !strings.Contains(stderr, "notes.slug") || !strings.Contains(stderr, "default") || !strings.Contains(stderr, "optional") {
				t.Fatalf("required field refusal does not explain itself:\n%s", stderr)
			}
		})
	}
}

func TestMigrationPlanNamesAMissingArtifactByItsModulePath(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	createInitialReviewedMigration(t, module)
	artifact := filepath.Join("migrations", "sqlite", "0001_initial.sql")
	if err := os.Remove(filepath.Join(module, artifact)); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "plan"}, &stdout, &stderr); code != 1 {
		t.Fatalf("migration plan code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	message := stderr.String()
	if strings.Contains(message, "<path>") || strings.Contains(message, "<module>") || strings.Contains(message, module) || strings.Count(message, filepath.ToSlash(artifact)) != 2 {
		t.Fatalf("missing artifact message = %s", message)
	}
}
