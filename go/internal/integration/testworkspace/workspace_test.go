package testworkspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

func TestConsumerModuleSetResolvesWithAndWithoutWorkspace(t *testing.T) {
	core := CoreRoot(t)
	authority := filepath.Join(filepath.Dir(core), "go.work")
	original, err := os.ReadFile(authority)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"workspace", "workspace symlink", "standalone"} {
		t.Run(mode, func(t *testing.T) {
			consumer := t.TempDir()
			module := "module application.test/selected\n\ngo 1.26.0\n\nrequire github.com/eleven-am/golem/go v0.0.0\n"
			if err := os.WriteFile(filepath.Join(consumer, "go.mod"), []byte(module), 0600); err != nil {
				t.Fatal(err)
			}
			source := `package selected
import (
 "github.com/eleven-am/golem/go/golem"
 "github.com/eleven-am/golem/go/provider/sqlite"
)
var Provider = golem.SQLite
var Open = sqlite.Open
`
			if err := os.WriteFile(filepath.Join(consumer, "selected.go"), []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			workspace := "off"
			if mode == "standalone" {
				LinkModule(t, core, consumer)
				RequireModuleLinks(t, core, consumer)
			} else {
				member := consumer
				if mode == "workspace symlink" {
					member = filepath.Join(t.TempDir(), "linked consumer")
					if err := os.Symlink(consumer, member); err != nil {
						t.Fatal(err)
					}
				}
				workspace = Create(t, core, member)
			}
			command := exec.Command("go", "list", "-mod=mod", "-deps", "-f", "{{.ImportPath}}", ".")
			command.Dir = consumer
			if mode != "standalone" {
				command.Args = []string{"go", "list", "-deps", "-f", "{{.ImportPath}}", "."}
			}
			command.Env = append(os.Environ(), "GOWORK="+workspace)
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("consumer resolution: %v\n%s", err, output)
			}
			if !strings.Contains(string(output), "github.com/ncruces/go-sqlite3") || strings.Contains(string(output), "github.com/jackc/pgx/") {
				t.Fatalf("selected-provider dependency graph=%s", output)
			}
		})
	}
	current, err := os.ReadFile(authority)
	if err != nil || string(current) != string(original) {
		t.Fatalf("repository workspace changed: %v", err)
	}
}

func TestConsumerModuleLinksRejectForeignOrIncompleteResolution(t *testing.T) {
	root := t.TempDir()
	consumer := filepath.Join(root, "consumer")
	members := []repositoryModule{
		{path: filepath.Join(root, "core"), identity: "example.test/core"},
		{path: filepath.Join(root, "sqlite"), identity: "example.test/sqlite"},
	}
	valid := "replace example.test/core => ../core\nreplace example.test/sqlite => ../sqlite\n"
	for _, scenario := range []struct {
		name         string
		replacements string
		wantError    bool
	}{
		{name: "complete", replacements: valid},
		{name: "missing", replacements: "replace example.test/core => ../core\n", wantError: true},
		{name: "foreign", replacements: valid + "replace example.test/foreign => ../foreign\n", wantError: true},
		{name: "wrong directory", replacements: strings.Replace(valid, "../sqlite", "../foreign", 1), wantError: true},
		{name: "version specific", replacements: strings.Replace(valid, "example.test/core =>", "example.test/core v1.0.0 =>", 1), wantError: true},
		{name: "remote target", replacements: strings.Replace(valid, "../core", "example.test/foreign v1.0.0", 1), wantError: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			encoded := fmt.Sprintf("module application.test/consumer\n\ngo 1.26.0\n\n%s", scenario.replacements)
			module, err := modfile.Parse("go.mod", []byte(encoded), nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyModuleLinks(module, members, consumer); (err != nil) != scenario.wantError {
				t.Fatalf("module links error=%v; want error=%v", err, scenario.wantError)
			}
		})
	}
}
