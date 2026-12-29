package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func writeNestedWritesModule(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.test/nested\n\ngo 1.26.0\n\nrequire github.com/eleven-am/golem/go v0.0.0\nreplace github.com/eleven-am/golem/go => " + filepath.ToSlash(commandModuleRoot) + "\n",
		"schema.go": `package nested

import "github.com/eleven-am/golem/go/golem"

type Actor struct{ ID int64 }

// User owns posts in the nested write test.
type User struct {
	_     struct{} ` + "`golem:\"model;id=nested.User;table=users\"`" + `
	// ID identifies the author.
	ID    int64    ` + "`db:\"id\" golem:\"id=nested.User.ID;pk\"`" + `
	// Posts are the entries written by the author.
	Posts []Post   ` + "`db:\"-\" golem:\"id=nested.User.Posts;relation=has_many;fields=id;references=author_id\"`" + `
}

// Post is an authored entry.
type Post struct {
	_        struct{} ` + "`golem:\"model;id=nested.Post;table=posts\"`" + `
	// ID identifies the entry.
	ID       int64    ` + "`db:\"id\" golem:\"id=nested.Post.ID;pk\"`" + `
	// AuthorID identifies the user who wrote the post.
	AuthorID int64    ` + "`db:\"author_id\" golem:\"id=nested.Post.AuthorID\"`" + `
	// Author is the user who wrote the post.
	Author   *User    ` + "`db:\"-\" golem:\"id=nested.Post.Author;relation=belongs_to;fields=author_id;references=id\"`" + `
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "nested_cli")
	golem.Actor[Actor](schema)
	golem.NestedWrites(schema, golem.NestedWrite)
	golem.Model[User](schema)
	golem.Model[Post](schema)
	golem.Providers(schema, golem.SQLite)
}

func (User) DefinePolicy(rules *golem.Rules[User], actor Actor) { _, _ = rules, actor }
func (Post) DefinePolicy(rules *golem.Rules[Post], actor Actor) { _, _ = rules, actor }
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func TestGenerateAndCheckReportTheNestedInputsANewLevelRemoves(t *testing.T) {
	t.Parallel()
	module := writeNestedWritesModule(t)
	createInitialReviewedMigration(t, module)
	args := []string{"generate", "--app-out", "./app"}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, args, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var first generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &first); err != nil || first.FormatVersion != 2 || first.NestedWrites.Baseline != "none" || len(first.NestedWrites.Changes) != 0 {
		t.Fatalf("first generation output=%s err=%v", stdout.String(), err)
	}

	schemaPath := filepath.Join(module, "schema.go")
	schema, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(schemaPath, bytes.Replace(schema, []byte("\tgolem.NestedWrites(schema, golem.NestedWrite)\n"), nil, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestBefore := treeSnapshot(t, filepath.Join(module, "app"))

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"check", "--app-out", "./app"}, &stdout, &stderr); code != 1 {
		t.Fatalf("check of a narrowed schema code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "golem: nested writes: User.posts (Post, nested=none) removes actions create.create") || !strings.Contains(stderr.String(), "restore with nested=write") {
		t.Fatalf("check stderr lacks the nested write summary:\n%s", stderr.String())
	}
	if after := treeSnapshot(t, filepath.Join(module, "app")); len(after) != len(manifestBefore) || after["zz_golem_graphql.schema.graphqls"] != manifestBefore["zz_golem_graphql.schema.graphqls"] {
		t.Fatal("check rewrote the published GraphQL schema")
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, args, &stdout, &stderr); code != 0 {
		t.Fatalf("generate of a narrowed schema code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var narrowed generateOutput
	if err := json.Unmarshal(stdout.Bytes(), &narrowed); err != nil {
		t.Fatal(err)
	}
	var posts, author bool
	for _, change := range narrowed.NestedWrites.Changes {
		switch {
		case change.Model == "User" && change.Field == "posts":
			posts = change.Level == ir.NestedNone && change.Restore == ir.NestedWrite && slices.Contains(change.RemovedActions, "update.delete")
		case change.Model == "Post" && change.Field == "author":
			author = change.Level == ir.NestedConnect && slices.Contains(change.RemovedActions, "create.create") && !slices.Contains(change.RemovedActions, "create.connect")
		}
	}
	if narrowed.NestedWrites.Baseline != "published" || !posts || !author {
		t.Fatalf("nestedWrites = %#v", narrowed.NestedWrites)
	}
}
