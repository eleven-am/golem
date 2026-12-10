package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/generate/publication"
)

type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("refused") }

func TestUsageErrorsExitTwoWithoutOutput(t *testing.T) {
	for _, arguments := range [][]string{nil, {"unknown"}, {"generate", "--schema", "."}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), t.TempDir(), arguments, &stdout, &stderr); code != 2 {
			t.Fatalf("arguments=%v code=%d stderr=%s", arguments, code, stderr.String())
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), "usage:") {
			t.Fatalf("arguments=%v stdout=%q stderr=%q", arguments, stdout.String(), stderr.String())
		}
	}
}

func TestInspectSocialGoldenAndDeterminism(t *testing.T) {
	t.Parallel()
	root := commandModuleRoot(t)
	args := []string{"inspect", "--schema", "./cmd/golem/testdata/social"}
	var first, second, firstErr, secondErr bytes.Buffer
	if code := runGolem(t, root, args, &first, &firstErr); code != 0 {
		t.Fatalf("first inspect code=%d stderr=%s", code, firstErr.String())
	}
	if code := runGolem(t, root, args, &second, &secondErr); code != 0 {
		t.Fatalf("second inspect code=%d stderr=%s", code, secondErr.String())
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("inspect output changed across identical runs")
	}
	// A compact golden pins the complete normalized JSON byte stream while the
	// structural assertions below explain the contract it represents.
	sum := sha256.Sum256(first.Bytes())
	if got, want := hex.EncodeToString(sum[:]), "6dda3a0a1d1b88b6fefd6fe9cc5aa1cbfa116c88764c946837657b7fdab2e935"; got != want {
		t.Fatalf("inspect golden digest = %s; want %s", got, want)
	}
	var output inspectOutput
	if err := json.Unmarshal(first.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output.FormatVersion != 2 || output.Contract.FormatVersion != ir.ContractFormatVersion || output.Contract.GraphQLABIVersion != 6 || len(output.Model.Models) != 6 || len(output.Model.Relations) != 8 || len(output.Contract.Models) != 6 || len(output.Contract.Methods) != 6 || len(output.Providers) != 2 || len(output.Policies) != 6 || len(output.PolicyOperators) != 41 {
		t.Fatalf("inspect output is incomplete: %#v", output)
	}
	for _, entry := range output.PolicyOperators {
		if entry.ID == 0 || entry.Name == "" || len(entry.DeclaredProviders) != 2 || len(entry.AgreementProviders) != 2 || !entry.TwoValued {
			t.Fatalf("inspect operator inventory is incomplete: %#v", entry)
		}
	}
	if output.ModelFingerprint == "" || output.ContractFingerprint == "" || output.GenerationDigest == "" {
		t.Fatal("inspect omitted fingerprints")
	}
	names := make([]string, 0, len(output.Model.Models))
	models := make(map[string]ir.ModelDeclIR, len(output.Model.Models))
	for _, model := range output.Model.Models {
		names = append(names, model.Go.Name)
		models[model.Go.Name] = model
		if model.ID == "" || model.PrimaryKey == nil || len(model.Fields) == 0 {
			t.Fatalf("model lacks stable identity/key/fields: %#v", model)
		}
		for _, field := range model.Fields {
			if field.ID == "" || field.Kind == "" || field.Scalar != nil && field.Scalar.Type.Kind == "" {
				t.Fatalf("field lacks exact normalized metadata: %#v", field)
			}
		}
	}
	sort.Strings(names)
	if expected := []string{"Comment", "Friendship", "Post", "PostTag", "Tag", "User"}; !reflect.DeepEqual(names, expected) {
		t.Fatalf("social model inventory = %v; want %v", names, expected)
	}
	if len(models["Friendship"].PrimaryKey.Fields) != 2 || len(models["PostTag"].PrimaryKey.Fields) != 2 {
		t.Fatal("social composite primary keys were not preserved")
	}
	friendshipIndex := models["Friendship"].Indexes
	if len(friendshipIndex) != 1 || len(friendshipIndex[0].Keys) != 2 || friendshipIndex[0].Keys[0].Column == nil || friendshipIndex[0].Keys[1].Column == nil || *friendshipIndex[0].Keys[0].Column == *friendshipIndex[0].Keys[1].Column {
		t.Fatalf("ordered friendship index was not preserved: %#v", friendshipIndex)
	}
	recursive := false
	for _, relation := range output.Model.Relations {
		recursive = recursive || relation.Name == "ReplyTree" && relation.SourceModel == relation.TargetModel
	}
	if !recursive {
		t.Fatal("recursive Comment relation is absent")
	}
	for _, contract := range output.Contract.Models {
		if !contract.Exposed || contract.GraphQLName == "" || len(contract.Fields) == 0 || contract.Roots.RelationGroupBy == "" {
			t.Fatalf("incomplete exposure contract: %#v", contract)
		}
		if contract.Aggregation != nil || contract.ScopedReads {
			t.Fatalf("plain social fixture unexpectedly enabled P6 analytics or scoped reads: %#v", contract)
		}
	}
	foundDefault, foundNullable, foundIndex := false, false, false
	for _, model := range output.Model.Models {
		foundIndex = foundIndex || len(model.Indexes) != 0
		for _, field := range model.Fields {
			if field.Scalar != nil {
				foundDefault = foundDefault || field.Scalar.Default != nil
				foundNullable = foundNullable || field.Scalar.Nullable
			}
		}
	}
	if !foundDefault || !foundNullable || !foundIndex {
		t.Fatalf("inspect omitted defaults/nullability/indexes: default=%v nullable=%v index=%v", foundDefault, foundNullable, foundIndex)
	}
	if output.Providers[0].Provider.Provider != ir.PostgreSQL || output.Providers[1].Provider.Provider != ir.SQLite {
		t.Fatalf("providers are not canonical: %#v", output.Providers)
	}
	for _, provider := range output.Providers {
		if provider.Fingerprint == "" || provider.SystemFingerprint == "" {
			t.Fatalf("inspect provider output omitted application or system fingerprint: %#v", provider)
		}
		if len(provider.Schema.System.Objects) != 5 {
			t.Fatalf("inspect provider output omitted a system object: %#v", provider.Schema.System)
		}
		foundOutbox, foundDelivery, foundUpsertGuard := false, false, false
		for _, object := range provider.Schema.System.Objects {
			foundOutbox = foundOutbox || object.Kind == physical.SystemOutbox && physical.IsOutboxSystemObjectV1(object)
			foundDelivery = foundDelivery || object.Kind == physical.SystemOutboxDelivery && physical.IsOutboxDeliverySystemObjectV1(object)
			foundUpsertGuard = foundUpsertGuard || object.Kind == physical.SystemUpsertGuard && physical.IsUpsertGuardSystemObjectV1(object)
		}
		if !foundOutbox || !foundDelivery || !foundUpsertGuard {
			t.Fatalf("inspect provider output omitted current system objects: %#v", provider.Schema.System)
		}
	}
	if _, err := os.Stat(filepath.Join(root, manifest.DefaultPath)); !os.IsNotExist(err) {
		t.Fatalf("inspect wrote a generated manifest: %v", err)
	}
}

func TestSingleProviderAndDefaultSchemaPattern(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"inspect"}, &stdout, &stderr); code != 0 {
		t.Fatalf("inspect code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var inspected inspectOutput
	if err := json.Unmarshal(stdout.Bytes(), &inspected); err != nil {
		t.Fatal(err)
	}
	if len(inspected.Providers) != 1 || inspected.Providers[0].Provider.Provider != ir.SQLite {
		t.Fatalf("single-provider inspect lowered %#v", inspected.Providers)
	}
	createInitialReviewedMigration(t, module)
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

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
		[]byte("\tID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`\n\tEmail *string `db:\"email\" golem:\"id=social.User.Email\"`"), 1)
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

func TestMigrationHistoryTamperFailsBeforeDatabaseWorkAndCheckReadsHistory(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"check", "--app-out", "./app", "--migrations", "migrations"}, &stdout, &stderr); code != 0 {
		t.Fatalf("check reviewed history code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	sqlPath := filepath.Join(module, "migrations", "sqlite", "0001_initial.sql")
	content, err := os.ReadFile(sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sqlPath, append(content, []byte("-- rewritten\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(t.TempDir(), "must-not-exist.db")
	stdout.Reset()
	stderr.Reset()
	code := runGolem(t, module, []string{"migration", "apply", "--provider", "sqlite", "--dsn", database}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "rewritten") {
		t.Fatalf("tampered apply code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(database); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("database was touched before history verification: %v", err)
	}
}

func TestMigrationNewRequiresExactApprovalAndPublishesNothingOnFailure(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	schemaPath := filepath.Join(module, "schema.go")
	schema, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	withEmail := bytes.Replace(schema,
		[]byte("\tID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`"),
		[]byte("\tID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`\n\tEmail *string `db:\"email\" golem:\"id=social.User.Email\"`"), 1)
	if err := os.WriteFile(schemaPath, withEmail, 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "new", "--name", "initial"}, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	if err := os.WriteFile(schemaPath, schema, 0o644); err != nil {
		t.Fatal(err)
	}
	before := treeSnapshot(t, filepath.Join(module, "migrations"))
	stdout.Reset()
	stderr.Reset()
	args := []string{"migration", "new", "--name", "drop_email"}
	if code := runGolem(t, module, args, &stdout, &stderr); code != 1 {
		t.Fatalf("missing approval code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	parts := strings.Fields(stderr.String())
	if len(parts) == 0 || !strings.Contains(stderr.String(), "requires --approve") {
		t.Fatalf("missing approval diagnostic = %q", stderr.String())
	}
	operationID := parts[len(parts)-1]
	if after := treeSnapshot(t, filepath.Join(module, "migrations")); !reflect.DeepEqual(before, after) {
		t.Fatal("failed approval check partially published migration history")
	}
	stdout.Reset()
	stderr.Reset()
	unknown := append(append([]string(nil), args...), "--approve", "unknown")
	if code := runGolem(t, module, unknown, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "requires --approve") {
		t.Fatalf("unknown approval code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if after := treeSnapshot(t, filepath.Join(module, "migrations")); !reflect.DeepEqual(before, after) {
		t.Fatal("unknown approval partially published migration history")
	}
	stdout.Reset()
	stderr.Reset()
	approved := append(append([]string(nil), args...), "--approve", operationID)
	if code := runGolem(t, module, approved, &stdout, &stderr); code != 0 {
		t.Fatalf("approved migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var output migrationNewOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || output.MigrationID != "0002_drop_email" {
		t.Fatalf("approved migration output=%#v err=%v", output, err)
	}
}

func TestCustomMigrationRootCarriesReviewedRenameIntoGeneration(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	var stdout, stderr bytes.Buffer
	initialArgs := []string{"migration", "new", "--name", "initial", "--migrations", "reviewed/schema"}
	if code := runGolem(t, module, initialArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("custom-root initial code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	schemaPath := filepath.Join(module, "schema.go")
	schema, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	replacements := [][2]string{
		{"type User struct {", "type Member struct {"},
		{"golem:\"model;id=social.User;table=users\"", "golem:\"model;table=members;renameFrom=social.User\""},
		{"golem:\"id=social.User.ID;pk\"", "golem:\"pk;renameFrom=social.User.ID\""},
		{"golem.Model[User](schema)", "golem.Model[Member](schema)"},
		{"func (User) DefinePolicy", "func (Member) DefinePolicy"},
		{"golem.Rules[User]", "golem.Rules[Member]"},
	}
	for _, replacement := range replacements {
		next := bytes.Replace(schema, []byte(replacement[0]), []byte(replacement[1]), 1)
		if bytes.Equal(next, schema) {
			t.Fatalf("rename fixture did not contain %q", replacement[0])
		}
		schema = next
	}
	if err := os.WriteFile(schemaPath, schema, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), "P1_RENAME_HISTORY_REQUIRED") {
		t.Fatalf("default-root rename generation code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	renameArgs := []string{"migration", "new", "--name", "rename_member", "--migrations", "reviewed/schema"}
	if code := runGolem(t, module, renameArgs, &stdout, &stderr); code != 0 {
		parts := strings.Fields(stderr.String())
		if code != 1 || len(parts) == 0 || !strings.Contains(stderr.String(), "requires --approve") {
			t.Fatalf("custom-root rename migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		renameArgs = append(renameArgs, "--approve", parts[len(parts)-1])
		stdout.Reset()
		stderr.Reset()
		if approvedCode := runGolem(t, module, renameArgs, &stdout, &stderr); approvedCode != 0 {
			t.Fatalf("approved custom-root rename migration code=%d stdout=%s stderr=%s", approvedCode, stdout.String(), stderr.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	generateArgs := []string{"generate", "--app-out", "./app", "--migrations", "reviewed/schema"}
	if code := runGolem(t, module, generateArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("custom-root rename generation code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestGenerateAndCheckRejectOrphanedDefaultMigrationRoot(t *testing.T) {
	for _, command := range []string{"generate", "check"} {
		t.Run(command, func(t *testing.T) {
			module := writeSingleProviderModule(t)
			orphan := filepath.Join(module, "migrations", "sqlite", "0001_orphan.sql")
			if err := os.MkdirAll(filepath.Dir(orphan), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(orphan, []byte("SELECT 1;\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), module, []string{command, "--app-out", "./app"}, &stdout, &stderr)
			if code != 1 || !strings.Contains(stderr.String(), "nonempty but has no") {
				t.Fatalf("orphaned %s code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
			}
			if _, err := os.Stat(filepath.Join(module, "app")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("orphaned history %s published generated output: %v", command, err)
			}
		})
	}
}

func TestInspectIgnoresPriorRegistryLocation(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	var before, after, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"inspect"}, &before, &stderr); code != 0 {
		t.Fatalf("inspect before generation code=%d stderr=%s", code, stderr.String())
	}
	createInitialReviewedMigration(t, module)
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./application"}, &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatalf("generate code=%d stderr=%s", code, stderr.String())
	}
	stderr.Reset()
	if code := runGolem(t, module, []string{"inspect"}, &after, &stderr); code != 0 {
		t.Fatalf("inspect after generation code=%d stderr=%s", code, stderr.String())
	}
	if !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatal("prior application registry location changed normalized inspect output")
	}
}

func TestGenerateMovesRegistryBetweenGeneratedOnlyPackages(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	createInitialReviewedMigration(t, module)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"generate", "--app-out", "./first"}, &stdout, &stderr); code != 0 {
		t.Fatalf("first generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	oldRegistry := filepath.Join(module, "first", "zz_golem_registry.gen.go")
	if _, err := os.Stat(oldRegistry); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./second"}, &stdout, &stderr); code != 0 {
		t.Fatalf("moved generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(oldRegistry); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale registry remains after app-out move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(module, "second", "zz_golem_registry.gen.go")); err != nil {
		t.Fatalf("new registry was not published: %v", err)
	}
}

func TestGeneratePublishesThenCheckIsReadOnlyAndDeterministic(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	createInitialReviewedMigration(t, module)
	migrationBefore := treeSnapshot(t, filepath.Join(module, "migrations"))
	args := []string{"generate", "--schema", ".", "--app-out", "./app"}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, args, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var generated generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &generated); err != nil {
		t.Fatal(err)
	}
	if generated.GenerationDigest == "" || len(generated.Changed) == 0 || generated.Checked {
		t.Fatalf("generate output = %#v", generated)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(manifest.DefaultPath)))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := manifest.Parse(manifestBytes)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.GenerationDigest != generated.GenerationDigest {
		t.Fatal("published manifest digest differs from command result")
	}
	before := artifactContents(t, module, parsed)

	stdout.Reset()
	stderr.Reset()
	checkArgs := []string{"check", "--schema", ".", "--app-out", "./app"}
	if code := runGolem(t, module, checkArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("check code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var checked generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &checked); err != nil || !checked.Checked || len(checked.Changed) != 0 || len(checked.Stale) != 0 {
		t.Fatalf("check output=%#v error=%v", checked, err)
	}
	if after := artifactContents(t, module, parsed); !reflect.DeepEqual(before, after) {
		t.Fatal("journal-free check modified manifest-owned files")
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, args, &stdout, &stderr); code != 0 {
		t.Fatalf("repeat generate code=%d stderr=%s", code, stderr.String())
	}
	var repeated generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &repeated); err != nil || repeated.GenerationDigest != generated.GenerationDigest || len(repeated.Changed) != 0 || len(repeated.Stale) != 0 {
		t.Fatalf("repeat generation = %#v, %v", repeated, err)
	}
	if migrationAfter := treeSnapshot(t, filepath.Join(module, "migrations")); !reflect.DeepEqual(migrationBefore, migrationAfter) {
		t.Fatal("ordinary generation changed reviewed migration history")
	}
}

func TestDiagnosticsAndFailedCheckDoNotPublishPartialOutput(t *testing.T) {
	t.Parallel()
	t.Run("diagnostics", func(t *testing.T) {
		t.Parallel()
		module := writeSocialModule(t, true)
		before := treeSnapshot(t, module)
		var stdout, stderr bytes.Buffer
		code := runGolem(t, module, []string{"generate", "--schema", ".", "--app-out", "./app"}, &stdout, &stderr)
		if code != 1 || !bytes.Contains(stdout.Bytes(), []byte("P1_BINDING_POLICY_SIGNATURE")) {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if after := treeSnapshot(t, module); !reflect.DeepEqual(before, after) {
			t.Fatal("diagnostic generation modified the module")
		}
	})
	t.Run("stale check", func(t *testing.T) {
		t.Parallel()
		module := writeSocialModule(t, false)
		createInitialReviewedMigration(t, module)
		var stdout, stderr bytes.Buffer
		generateArgs := []string{"generate", "--schema", ".", "--app-out", "./app"}
		if code := runGolem(t, module, generateArgs, &stdout, &stderr); code != 0 {
			t.Fatal(stderr.String())
		}
		target := filepath.Join(module, "app", "zz_golem_registry.gen.go")
		tampered := []byte("// Code generated by golem. DO NOT EDIT.\npackage app\n")
		if err := os.WriteFile(target, tampered, 0o644); err != nil {
			t.Fatal(err)
		}
		before := treeSnapshot(t, module)
		stdout.Reset()
		stderr.Reset()
		code := runGolem(t, module, []string{"check", "--schema", ".", "--app-out", "./app"}, &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "generated artifacts are stale") {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if after := treeSnapshot(t, module); !reflect.DeepEqual(before, after) {
			t.Fatal("failed journal-free check modified module files")
		}
	})
}

func TestInspectDoesNotBypassProviderExtensionFailure(t *testing.T) {
	root := commandModuleRoot(t)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), root, []string{"inspect", "--schema", "./cmd/golem/testdata/extension"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "is PostgreSQL-scoped") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, manifest.DefaultPath)); !os.IsNotExist(err) {
		t.Fatalf("failed provider lowering wrote a manifest: %v", err)
	}
}

func TestCheckRecoversInterruptedPublicationBeforeOutputValidation(t *testing.T) {
	module := t.TempDir()
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module example.test/recovery\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	build := func(body string) manifest.Result {
		t.Helper()
		result, err := manifest.Build(manifest.Request{
			ModelFingerprint: ir.Fingerprint("model"), ContractFingerprint: ir.Fingerprint("contract"),
			Artifacts: []manifest.Artifact{{
				Path: "generated/value.gen.go", Kind: manifest.ArtifactModelGo,
				Content: []byte(manifest.GeneratedHeader + "\npackage generated\n" + body), GeneratedHeader: manifest.GeneratedHeader,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if _, err := publication.Apply(context.Background(), publication.Request{ModuleDir: module, Prospective: build("const Value = 1\n")}); err != nil {
		t.Fatal(err)
	}
	injected := false
	_, err := publication.Apply(context.Background(), publication.Request{
		ModuleDir: module, Prospective: build("const Value = 2\n"),
		Inject: func(step publication.Step, _ string) error {
			if !injected && step == publication.StepJournaled {
				injected = true
				return errors.New("simulated crash")
			}
			return nil
		},
	})
	if err == nil || !injected {
		t.Fatalf("interrupted publication was not created: %v", err)
	}

	var stdout, stderr bytes.Buffer
	outside := filepath.Join(filepath.Dir(module), "outside")
	code := run(context.Background(), module, []string{"check", "--schema", ".", "--app-out", outside}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "must be inside module") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(module, ".golem", "generation-journal.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal was not recovered before output validation: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(module, "generated", "value.gen.go"))
	if err != nil || !bytes.Contains(content, []byte("Value = 1")) {
		t.Fatalf("recovery did not restore the old generation: content=%q err=%v", content, err)
	}
}

func TestCheckRoutesRecoveryForAnotherPublicationOwner(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	other, err := manifest.Build(manifest.Request{
		ModelFingerprint:    ir.Fingerprint(strings.Repeat("a", 64)),
		ContractFingerprint: ir.Fingerprint(strings.Repeat("b", 64)),
		Artifacts: []manifest.Artifact{{
			Path: "other/value.gen.go", Kind: manifest.ArtifactModelGo,
			Content: []byte(manifest.GeneratedHeader + "\npackage other\n"), GeneratedHeader: manifest.GeneratedHeader,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	injected := false
	_, err = publication.Apply(context.Background(), publication.Request{
		ModuleDir: module, ManifestPath: "other/manifest.json", Prospective: other,
		Inject: func(step publication.Step, _ string) error {
			if !injected && step == publication.StepJournaled {
				injected = true
				return errors.New("simulated unrelated publication crash")
			}
			return nil
		},
	})
	if err == nil || !injected {
		t.Fatalf("interrupted unrelated publication was not created: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"check", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("check did not route recovery code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(module, ".golem", "generation-journal.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("routed command recovery left journal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(module, "other", "manifest.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rolled-back unrelated inventory remains: %v", err)
	}
}

func writeSocialModule(t *testing.T, invalidBinding bool) string {
	t.Helper()
	directory := t.TempDir()
	repository := commandModuleRoot(t)
	files := map[string]string{
		"go.mod": "module example.test/social\n\ngo 1.26.0\n\nrequire github.com/eleven-am/golem/go v0.0.0\nreplace github.com/eleven-am/golem/go => " + filepath.ToSlash(repository) + "\n",
	}
	actorType := "Actor"
	if invalidBinding {
		actorType = "string"
	}
	files["schema.go"] = `package social

import "github.com/eleven-am/golem/go/golem"

type Actor struct{ ID int64 }

type User struct {
	_ struct{} ` + "`golem:\"model;id=social.User;table=users\"`" + `
	ID int64 ` + "`db:\"id\" golem:\"id=social.User.ID;pk\"`" + `
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "social_cli")
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Providers(schema, golem.SQLite, golem.PostgreSQL)
}

func (User) DefinePolicy(rules *golem.Rules[User], actor ` + actorType + `) {
	_ = rules
	_ = actor
}
`
	paths := make([]string, 0, len(files))
	for name := range files {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	for _, name := range paths {
		absolute := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, []byte(files[name]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func writeSingleProviderModule(t *testing.T) string {
	t.Helper()
	directory := writeSocialModule(t, false)
	filename := filepath.Join(directory, "schema.go")
	content, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte("golem.Providers(schema, golem.SQLite, golem.PostgreSQL)"), []byte("golem.Providers(schema, golem.SQLite)"), 1)
	if err := os.WriteFile(filename, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return directory
}

func createInitialReviewedMigration(t *testing.T, module string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "new", "--name", "initial"}, &stdout, &stderr); code != 0 {
		t.Fatalf("initial reviewed migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func artifactContents(t *testing.T, module string, value manifest.Manifest) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, entry := range value.Artifacts {
		content, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(entry.Path)))
		if err != nil {
			t.Fatal(err)
		}
		result[entry.Path] = string(content)
	}
	content, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(manifest.DefaultPath)))
	if err != nil {
		t.Fatal(err)
	}
	result[manifest.DefaultPath] = string(content)
	return result
}

func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(relative)] = string(content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

const (
	golemProcessVariable          = "GOLEM_CLI_TEST_PROCESS"
	golemProcessDirectoryVariable = "GOLEM_CLI_TEST_PROCESS_DIRECTORY"
)

func TestMain(m *testing.M) {
	if os.Getenv(golemProcessVariable) == "1" {
		os.Exit(run(context.Background(), os.Getenv(golemProcessDirectoryVariable), os.Args[1:], os.Stdout, os.Stderr))
	}
	code := m.Run()
	if err := removeEvolutionBaselines(); err != nil && code == 0 {
		code = 1
	}
	os.Exit(code)
}

func runGolem(t testing.TB, directory string, arguments []string, stdout, stderr io.Writer) int {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, arguments...)
	command.Dir = directory
	command.Env = append(os.Environ(), golemProcessVariable+"=1", golemProcessDirectoryVariable+"="+directory)
	command.Stdout = stdout
	command.Stderr = stderr
	err = command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode()
	default:
		t.Fatalf("golem %s process: %v", strings.Join(arguments, " "), err)
		return 0
	}
}

func commandModuleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestGenerateOutputOnlyEnumsPreservesReviewedHistory(t *testing.T) {
	module := writeOutputEnumModule(t, false)
	schemaPath := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	createInitialReviewedMigration(t, module)
	history := treeSnapshot(t, filepath.Join(module, "migrations"))
	content = bytes.Replace(content, []byte("type Detail struct { Label string }"), []byte("type Detail struct { Label DisplayState }"), 1)
	content = append(content, []byte(outputEnumDeclarations)...)
	for _, state := range []string{"ready", "done"} {
		content = bytes.ReplaceAll(content, []byte(`= "ready"`), []byte(`= "`+state+`"`))
		if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{"generate", "check"} {
			var stdout, stderr bytes.Buffer
			if code := runGolem(t, module, []string{command, "--app-out", "./app"}, &stdout, &stderr); code != 0 {
				t.Fatalf("output-only enum %s %s code=%d stdout=%s stderr=%s", state, command, code, stdout.String(), stderr.String())
			}
		}
		if after := treeSnapshot(t, filepath.Join(module, "migrations")); !reflect.DeepEqual(history, after) {
			t.Fatal("output-only enum generation changed reviewed history")
		}
	}
	database := filepath.Join(module, "enum.db")
	var applied, applyErrors bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "apply", "--provider", "sqlite", "--dsn", database}, &applied, &applyErrors); code != 0 {
		t.Fatalf("apply unchanged history code=%d stdout=%s stderr=%s", code, applied.String(), applyErrors.String())
	}
	consumer := `package social_test
import (
 "context"
 "testing"
 schema "example.test/social"
 "example.test/social/app"
 "github.com/eleven-am/golem/go/provider/sqlite"
)
func TestOpenWithOutputOnlyEnum(t *testing.T) {
 ctx := context.Background()
 database, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: "file:enum.db"})
 if err != nil { t.Fatal(err) }
 defer database.Close()
 for range 2 {
  openContext, cancel := context.WithCancel(ctx)
  application, err := app.Open(openContext, app.Config[int64]{Database:database, ResolvePrincipal:func(context.Context,int64)(schema.Actor,error){return schema.Actor{},nil}})
  if err != nil { cancel(); t.Fatal(err) }
  _, err = application.ForPrincipal(openContext, 1)
  cancel()
  if err != nil { t.Fatal(err) }
 }
}
`
	if err := os.WriteFile(filepath.Join(module, "enum_open_test.go"), []byte(consumer), 0o644); err != nil {
		t.Fatal(err)
	}
	modfile, err := os.OpenFile(filepath.Join(module, "go.mod"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := modfile.WriteString("\nreplace github.com/eleven-am/golem/go/provider/sqlite => " + filepath.ToSlash(filepath.Join(commandModuleRoot(t), "provider", "sqlite")) + "\n")
	closeErr := modfile.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("consumer module write=%v close=%v", writeErr, closeErr)
	}
	quickstartGo(t, module, "test", "-p=1", "-count=1", ".")
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "new", "--name", "output_only"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "contract-only") {
		t.Fatalf("output-only enum created storage migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	content = bytes.Replace(content, []byte("ID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`"), []byte("ID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`\n\tState DisplayState `db:\"state\"`"), 1)
	if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "migration") {
		t.Fatalf("stored enum bypassed history code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

const outputEnumDeclarations = `
type DisplayState string
const DisplayStateReady DisplayState = "ready"
func (DisplayState) GolemEnum() golem.EnumSpec[DisplayState] {
 return golem.DefineEnum(golem.EnumValue(DisplayStateReady))
}
`

func writeOutputEnumModule(t *testing.T, enumField bool) string {
	t.Helper()
	module := writeSingleProviderModule(t)
	schemaPath := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	declarations := `
func (User) GolemModel() golem.ModelSpec[User] {
 return golem.DefineModel(golem.GraphQL[User]())
}
type Detail struct { Label string }
func DefineGraphQL(graphql *golem.GraphQLSchema) {
 golem.Output[Detail](graphql, "Detail")
}
`
	if enumField {
		declarations = strings.Replace(declarations, "Label string", "Label DisplayState", 1) + outputEnumDeclarations
	}
	content = append(content, []byte(declarations)...)
	if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return module
}

func TestGenerateRemovesOutputEnumFromReviewedHead(t *testing.T) {
	module := writeOutputEnumModule(t, true)
	createInitialReviewedMigration(t, module)
	before := treeSnapshot(t, filepath.Join(module, "migrations"))
	schemaPath := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte("Label DisplayState"), []byte("Label string"), 1)
	content = bytes.Replace(content, []byte(outputEnumDeclarations), nil, 1)
	if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"generate", "check"} {
		var stdout, stderr bytes.Buffer
		if code := runGolem(t, module, []string{command, "--app-out", "./app"}, &stdout, &stderr); code != 0 {
			t.Fatalf("remove enum %s code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
		}
	}
	if after := treeSnapshot(t, filepath.Join(module, "migrations")); !reflect.DeepEqual(before, after) {
		t.Fatal("removing output enum changed reviewed history")
	}
}
