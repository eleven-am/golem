package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"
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

// User is an account in the social application.
type User struct {
	_ struct{} ` + "`golem:\"model;id=social.User;table=users\"`" + `
	// ID identifies the account.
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
