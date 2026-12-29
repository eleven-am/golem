package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func TestMigrationNewIncrementalApplyAndAlreadyCurrent(t *testing.T) {
	module := writeSingleProviderModule(t)
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), module, []string{"migration", "new", "--name", "initial"}, &stdout, &stderr); code != 0 {
		t.Fatalf("initial migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var initial migrationNewOutput
	if err := json.Unmarshal(stdout.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.MigrationID != "0001_initial" || !reflect.DeepEqual(initial.Providers, []ir.Provider{ir.SQLite}) {
		t.Fatalf("initial migration output = %#v", initial)
	}
	for _, name := range []string{
		"migrations/.golem-publication.json",
		"migrations/models/0001_initial.before.snapshot.json",
		"migrations/models/0001_initial.after.snapshot.json",
		"migrations/sqlite/0001_initial.sql",
		"migrations/sqlite/0001_initial.before.snapshot.json",
		"migrations/sqlite/0001_initial.after.snapshot.json",
		"migrations/sqlite/manifest.json",
	} {
		if _, err := os.Stat(filepath.Join(module, filepath.FromSlash(name))); err != nil {
			t.Fatalf("missing migration artifact %s: %v", name, err)
		}
	}

	schemaPath := filepath.Join(module, "schema.go")
	schema, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	schema = bytes.Replace(schema,
		[]byte("\tID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`"),
		[]byte("\tID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`\n\t// Email is the account contact address.\n\tEmail *string `db:\"email\" golem:\"id=social.User.Email\"`"), 1)
	if err := os.WriteFile(schemaPath, schema, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"generate", "check"} {
		stdout.Reset()
		stderr.Reset()
		if code := run(context.Background(), module, []string{command, "--app-out", "./app"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "differs from the reviewed migration head") {
			t.Fatalf("pending-schema %s code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), module, []string{"migration", "new", "--name", "add_email"}, &stdout, &stderr); code != 0 {
		t.Fatalf("incremental migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var incremental migrationNewOutput
	if err := json.Unmarshal(stdout.Bytes(), &incremental); err != nil || incremental.MigrationID != "0002_add_email" {
		t.Fatalf("incremental migration output=%#v err=%v", incremental, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generation after reviewed migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var reviewedGeneration generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &reviewedGeneration); err != nil || reviewedGeneration.GenerationDigest == "" {
		t.Fatalf("reviewed generation output=%#v err=%v", reviewedGeneration, err)
	}
	generatedManifestBytes, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(manifest.DefaultPath)))
	if err != nil {
		t.Fatal(err)
	}
	generatedManifest, err := manifest.Parse(generatedManifestBytes)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.FormatVersion != 2 {
		t.Fatalf("generated manifest format constant = %d", manifest.FormatVersion)
	}
	if generatedManifest.FormatVersion != manifest.FormatVersion || len(generatedManifest.ProviderFingerprints) != 1 || generatedManifest.ProviderFingerprints[0].MigrationFingerprint == "" {
		t.Fatalf("generated manifest did not bind reviewed history: %#v", generatedManifest.ProviderFingerprints)
	}
	registrySource, err := os.ReadFile(filepath.Join(module, "app", "zz_golem_registry.gen.go"))
	if err != nil || !bytes.Contains(registrySource, []byte("GeneratedProviderSchemaDocumentWithMigration")) {
		t.Fatalf("generated registry did not embed reviewed history: err=%v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("repeat reviewed generation code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var repeatedReviewedGeneration generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &repeatedReviewedGeneration); err != nil || repeatedReviewedGeneration.GenerationDigest != reviewedGeneration.GenerationDigest || len(repeatedReviewedGeneration.Changed) != 0 {
		t.Fatalf("reviewed generation digest is unstable: first=%#v repeated=%#v err=%v", reviewedGeneration, repeatedReviewedGeneration, err)
	}

	concurrentDatabase := filepath.Join(t.TempDir(), "concurrent.db")
	type commandResult struct {
		code   int
		stdout string
		stderr string
	}
	results := make([]commandResult, 2)
	var wait sync.WaitGroup
	for index := range results {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			var commandOut, commandErr bytes.Buffer
			arguments := []string{"migration", "apply", "--provider", "sqlite", "--dsn", concurrentDatabase}
			results[index] = commandResult{code: run(context.Background(), module, arguments, &commandOut, &commandErr), stdout: commandOut.String(), stderr: commandErr.String()}
		}(index)
	}
	wait.Wait()
	for index, result := range results {
		if result.code != 0 {
			t.Fatalf("concurrent apply %d code=%d stdout=%s stderr=%s", index, result.code, result.stdout, result.stderr)
		}
	}
	var concurrentOut, concurrentErr bytes.Buffer
	concurrentArgs := []string{"migration", "apply", "--provider", "sqlite", "--dsn", concurrentDatabase}
	if code := run(context.Background(), module, concurrentArgs, &concurrentOut, &concurrentErr); code != 0 {
		t.Fatalf("concurrent final verification code=%d stderr=%s", code, concurrentErr.String())
	}
	var concurrentCurrent migrationApplyOutput
	if err := json.Unmarshal(concurrentOut.Bytes(), &concurrentCurrent); err != nil || len(concurrentCurrent.Applied) != 0 {
		t.Fatalf("concurrent final output=%#v err=%v", concurrentCurrent, err)
	}

	database := filepath.Join(t.TempDir(), "application.db")
	stdout.Reset()
	stderr.Reset()
	applyArgs := []string{"migration", "apply", "--provider", "sqlite", "--dsn", database}
	if code := run(context.Background(), module, applyArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("apply code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var applied migrationApplyOutput
	if err := json.Unmarshal(stdout.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Provider != ir.SQLite || !reflect.DeepEqual(applied.Applied, []migration.MigrationID{"0001_initial", "0002_add_email"}) {
		t.Fatalf("apply output = %#v", applied)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), module, applyArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("already-current apply code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &applied); err != nil || len(applied.Applied) != 0 {
		t.Fatalf("already-current apply output=%#v err=%v", applied, err)
	}
}

func TestMigrationBackfillAttachReadFailureRedactsAbsolutePath(t *testing.T) {
	module := writeSocialModule(t, false)
	const canary = "GOLEM_PRIVATE_BACKFILL_PATH_CANARY"
	missing := filepath.Join(t.TempDir(), canary, "reviewed.sql")
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), module, []string{
		"migration", "backfill", "attach",
		"--migration", "0002_required_slug",
		"--field", "Post.Slug",
		"--file", missing,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("failure wrote stdout %q", stdout.String())
	}
	if got := stderr.String(); !strings.Contains(got, "reviewed backfill file could not be read") || strings.Contains(got, canary) || strings.Contains(got, missing) {
		t.Fatalf("redaction failure stderr=%q", got)
	}
}

func TestMigrationBackfillAttachRendersReviewedTypedPlanBeforePublishing(t *testing.T) {
	for _, test := range []struct {
		name      string
		providers string
		sql       string
	}{
		{
			name:      "postgresql",
			providers: "golem.Providers(schema, golem.PostgreSQL)",
			sql:       "UPDATE \"public\".\"users\" SET \"slug\" = 'unknown' WHERE \"slug\" IS NULL;\n",
		},
		{
			name:      "sqlite",
			providers: "golem.Providers(schema, golem.SQLite)",
			sql:       "UPDATE \"users\" SET \"slug\" = 'unknown' WHERE \"slug\" IS NULL;\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			module := writeSocialModule(t, false)
			schemaPath := filepath.Join(module, "schema.go")
			content, err := os.ReadFile(schemaPath)
			if err != nil {
				t.Fatal(err)
			}
			content = bytes.Replace(content, []byte("golem.Providers(schema, golem.SQLite, golem.PostgreSQL)"), []byte(test.providers), 1)
			if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
				t.Fatal(err)
			}
			createInitialReviewedMigration(t, module)

			content, err = os.ReadFile(schemaPath)
			if err != nil {
				t.Fatal(err)
			}
			content = bytes.Replace(content,
				[]byte("ID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`"),
				[]byte("ID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`\n\tSlug string `db:\"slug\" golem:\"id=social.User.Slug\"`"), 1)
			if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), module, []string{"migration", "new", "--name", "required_slug"}, &stdout, &stderr); code != 0 {
				t.Fatalf("pending migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			var pending migrationNewOutput
			if err := json.Unmarshal(stdout.Bytes(), &pending); err != nil || !pending.Pending || pending.MigrationID != "0002_required_slug" {
				t.Fatalf("pending output=%#v err=%v", pending, err)
			}
			reviewedPath := filepath.Join(module, "reviewed.sql")
			if err := os.WriteFile(reviewedPath, []byte(test.sql), 0o644); err != nil {
				t.Fatal(err)
			}
			attachArgs := []string{
				"migration", "backfill", "attach", "--migration", "0002_required_slug",
				"--field", "User.Slug", "--file", reviewedPath,
			}
			beforeOutputFailure := treeSnapshot(t, module)
			stderr.Reset()
			if code := run(context.Background(), module, attachArgs, refusingWriter{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "migration plan output could not be written") {
				t.Fatalf("refused report output code=%d stderr=%s", code, stderr.String())
			}
			if afterOutputFailure := treeSnapshot(t, module); !reflect.DeepEqual(afterOutputFailure, beforeOutputFailure) {
				t.Fatal("attach published or removed its draft after report output failed")
			}
			stdout.Reset()
			stderr.Reset()
			if code := run(context.Background(), module, attachArgs, &stdout, &stderr); code != 0 {
				t.Fatalf("attach code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if got := stdout.String(); !strings.Contains(got, "Migration plan: reviewed") || !strings.Contains(got, "reviewed backfill") || !strings.Contains(got, "manual data transform") {
				t.Fatalf("attach omitted typed reviewed plan:\n%s", got)
			}
			if stderr.Len() != 0 {
				t.Fatalf("attach stderr=%s", stderr.String())
			}
			if _, err := os.Stat(filepath.Join(module, "migrations", ".golem-pending-backfill.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("pending draft remains after publication: %v", err)
			}
			manifestBytes, err := os.ReadFile(filepath.Join(module, "migrations", test.name, "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			var history migration.Manifest
			if err := json.Unmarshal(manifestBytes, &history); err != nil || len(history.Entries) != 2 || history.Entries[1].ID != "0002_required_slug" {
				t.Fatalf("published history=%#v err=%v", history.Entries, err)
			}
		})
	}
}
