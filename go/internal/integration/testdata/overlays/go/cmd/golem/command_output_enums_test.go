package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGenerateOutputOnlyEnumsPreservesReviewedHistory(t *testing.T) {
	module := writeOutputEnumModule(t, false)
	schemaPath := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	createInitialReviewedMigration(t, module)
	history := treeSnapshot(t, filepath.Join(module, "migrations"))
	content = bytes.Replace(content, []byte("Label string"), []byte("Label DisplayState"), 1)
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
	_, writeErr := modfile.WriteString("\nreplace github.com/eleven-am/golem/go/provider/sqlite => " + filepath.ToSlash(filepath.Join(commandModuleRoot, "provider", "sqlite")) + "\n")
	closeErr := modfile.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("consumer module write=%v close=%v", writeErr, closeErr)
	}
	quickstartGo(t, module, "test", "-p=1", "-count=1", ".")
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "new", "--name", "output_only"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "contract-only") {
		t.Fatalf("output-only enum created storage migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	content = bytes.Replace(content, []byte("ID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`"), []byte("ID int64 `db:\"id\" golem:\"id=social.User.ID;pk\"`\n\t// State is the display status persisted with the account.\n\tState DisplayState `db:\"state\"`"), 1)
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
// DisplayState is the status shown alongside a detail.
type DisplayState string
// DisplayStateReady marks a detail available for display.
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
// Detail is the account detail provided to a display.
type Detail struct {
 // Label is the account’s display label.
 Label string
}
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
