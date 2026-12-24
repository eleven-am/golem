package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func writeSocialModule(t *testing.T, invalidBinding bool) string {
	t.Helper()
	directory := t.TempDir()
	repository := commandModuleRoot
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
