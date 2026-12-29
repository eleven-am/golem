package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/migration/explain"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func TestSchemaDocumentationBlocksGenerationAndChecking(t *testing.T) {
	files := quickstartDocumentedFiles(t, documentedChapter(t, "quickstart"))
	const comment = "// Title is the heading shown in the notebook."
	source := files["notes/schema.go"]
	if !strings.Contains(source, comment) {
		t.Fatal("documented quickstart no longer contains the field description")
	}
	files["notes/schema.go"] = strings.Replace(source, comment, "// Title TODO", 1)
	dir := writeDocumentedModule(t, "notes", files)
	var preview, previewErr bytes.Buffer
	if code := runGolem(t, dir, []string{"inspect", "--docs", "--schema", "./notes"}, &preview, &previewErr); code != 0 {
		t.Fatalf("inspect --docs exited %d\n%s\n%s", code, preview.String(), previewErr.String())
	}
	var documentation inspectDocumentationOutput
	if err := json.Unmarshal(preview.Bytes(), &documentation); err != nil {
		t.Fatal(err)
	}
	if documentation.FormatVersion != 1 || !strings.Contains(documentation.SDL, "type Note") || strings.Contains(documentation.SDL, "Title TODO") ||
		len(documentation.Diagnostics) != 1 || documentation.Diagnostics[0].Code != "P5_SCHEMA_DESCRIPTION" ||
		!strings.Contains(preview.String(), "Note.title") {
		t.Fatalf("unexpected documentation preview: %s", preview.String())
	}
	for _, args := range [][]string{
		{"check", "--docs", "--schema", "./notes"},
		{"check", "--schema", "./notes", "--app-out", "./notes"},
		{"generate", "--schema", "./notes", "--app-out", "./notes"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runGolem(t, dir, args, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), "P5_SCHEMA_DESCRIPTION") || !strings.Contains(stdout.String(), "Note.title") {
			t.Fatalf("%v exited %d\n%s\n%s", args, code, stdout.String(), stderr.String())
		}
	}
	artifacts, err := filepath.Glob(filepath.Join(dir, "notes", "zz_golem*"))
	if err != nil || len(artifacts) != 0 {
		t.Fatalf("failed generation left files %v, error %v", artifacts, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes/schema.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"check", "--docs", "--schema", "./notes"}
	if code := runGolem(t, dir, args, &stdout, &stderr); code != 0 {
		t.Fatalf("documented schema exited %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
}

func TestSchemaDocumentationOnlyChangePreservesMigrationAndClientIdentity(t *testing.T) {
	files := quickstartDocumentedFiles(t, documentedChapter(t, "quickstart"))
	dir := writeDocumentedModule(t, "notes", files)
	read := func(name string) []byte {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	runP8Command(t, dir, "migration", "new", "--schema", "./notes", "--name", "init")
	generate := []string{"generate", "--schema", "./notes", "--app-out", "./notes"}
	runP8Command(t, dir, generate...)
	before, err := manifest.Parse(read(manifest.DefaultPath))
	if err != nil {
		t.Fatal(err)
	}
	planArgs := []string{"--json", "--schema", "./notes"}
	planBefore := runMigrationPlanBytes(t, dir, planArgs)
	if plan := decodeMigrationPlanJSON(t, planBefore); plan.Status != string(explain.StatusNoChanges) {
		t.Fatalf("initial migration plan: %s", planBefore)
	}
	history := treeSnapshot(t, filepath.Join(dir, "migrations"))
	const oldComment = "Note is an entry in the application notebook."
	const newComment = "Note records an entry in the signed-in user's notebook."
	const schema = "notes/schema.go"
	source := files[schema]
	if !strings.Contains(source, oldComment) {
		t.Fatal("quickstart is missing its original note description")
	}
	if err := os.WriteFile(filepath.Join(dir, schema), []byte(strings.Replace(source, oldComment, newComment, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	runP8Command(t, dir, generate...)
	after, err := manifest.Parse(read(manifest.DefaultPath))
	if err != nil {
		t.Fatal(err)
	}
	if before.ModelFingerprint != after.ModelFingerprint || before.ContractFingerprint != after.ContractFingerprint ||
		!reflect.DeepEqual(before.ProviderFingerprints, after.ProviderFingerprints) {
		t.Fatal("a doc-only edit changed model, provider or client identity")
	}
	if plan := runMigrationPlanBytes(t, dir, planArgs); !bytes.Equal(planBefore, plan) {
		t.Fatalf("a doc-only edit changed the migration plan:\n%s\n%s", planBefore, plan)
	}
	if afterHistory := treeSnapshot(t, filepath.Join(dir, "migrations")); !reflect.DeepEqual(history, afterHistory) {
		t.Fatal("a doc-only edit changed reviewed migration files")
	}
	for _, path := range []string{"notes/zz_golem_graphql.schema.graphqls", "notes/zz_golem_client.gen.ts"} {
		content := string(read(path))
		if !strings.Contains(content, newComment) || strings.Contains(content, oldComment) {
			t.Errorf("%s did not replace the original description", path)
		}
	}
}
