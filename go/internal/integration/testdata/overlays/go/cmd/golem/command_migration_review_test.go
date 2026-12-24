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
	"testing"
)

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
