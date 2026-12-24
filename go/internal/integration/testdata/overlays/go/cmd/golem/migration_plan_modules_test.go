package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writePostgreSQLWideningModule(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	repository := commandModuleRoot
	files := map[string]string{
		"go.mod": "module example.test/secure\n\ngo 1.26.0\n\nrequire github.com/eleven-am/golem/go v0.0.0\nreplace github.com/eleven-am/golem/go => " + filepath.ToSlash(repository) + "\n",
		"schema.go": `package secure

import "github.com/eleven-am/golem/go/golem"

type Actor struct{ ID int64 }
type User struct {
	_ struct{} ` + "`golem:\"model;id=secure.User;table=privacy_table_canary\"`" + `
	ID int64 ` + "`db:\"id\" golem:\"id=secure.User.ID;pk\"`" + `
	Name *string ` + "`db:\"name\" golem:\"id=secure.User.Name;type=varchar(16)\"`" + `
}
func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "privacy_namespace_canary")
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Providers(schema, golem.PostgreSQL)
}
func (User) DefinePolicy(rules *golem.Rules[User], actor Actor) { _, _ = rules, actor }
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func createReviewedBackfill(t *testing.T) (string, string) {
	t.Helper()
	module := writePostgreSQLWideningModule(t)
	createInitialReviewedMigration(t, module)
	schemaPath := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	content = addRequiredSlugField(t, content)
	if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "new", "--name", "required_slug"}, &stdout, &stderr); code != 0 {
		t.Fatalf("create pending code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var pending migrationNewOutput
	if err := json.Unmarshal(stdout.Bytes(), &pending); err != nil || !pending.Pending {
		t.Fatalf("pending=%#v err=%v", pending, err)
	}
	reviewedPath := filepath.Join(module, "reviewed.sql")
	if err := os.WriteFile(reviewedPath, []byte("UPDATE \"privacy_namespace_canary\".\"privacy_table_canary\" SET \"slug\" = 'unknown' WHERE \"slug\" IS NULL;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"migration", "backfill", "attach", "--migration", string(pending.MigrationID), "--field", "User.Slug", "--file", reviewedPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("attach pending code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	return module, string(pending.MigrationID)
}

func addRequiredSlugField(t *testing.T, content []byte) []byte {
	t.Helper()
	needle := []byte("\tName *string `db:\"name\" golem:\"id=secure.User.Name;type=varchar(16)\"`")
	replacement := append(append([]byte(nil), needle...), []byte("\n\tSlug string `db:\"slug\" golem:\"id=secure.User.Slug\"`")...)
	result := bytes.Replace(content, needle, replacement, 1)
	if bytes.Equal(result, content) {
		t.Fatal("required-slug fixture did not contain the optional name field")
	}
	return result
}
